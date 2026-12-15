// Package kafkaconsumer is the consume loop of the Kafka consumers of the services, and the config of their readers.
package kafkaconsumer

import (
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"time"

	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/segmentio/kafka-go"
)

// DefaultCommitInterval is the longest a handled message waits for its commit, unless a consumer sets its own.
const DefaultCommitInterval = time.Minute

// retryDelay is the wait before the first retry of a failed message; each next retry waits twice as long,
// up to maxRetryDelay.
var retryDelay = time.Second

var maxRetryDelay = 30 * time.Second

// commitTimeout bounds a commit. On shutdown ctx is done already, and a broker that does not answer must not
// keep the consumer from stopping.
var commitTimeout = 5 * time.Second

// Handler handles a message of the event it is registered for. It returns nil once the message is handled,
// and an error marked by Permanent when no retry can handle it. Any other error is taken as transient:
// the message is handled again, so a handler is to be idempotent.
type Handler func(message kafka.Message) error

// Consumer fetches the messages of a reader, hands each to the handler of its event and commits them in batches.
//
// A message whose handler fails is never committed past: the consumer handles it again, with no fetch in
// between, 1 second later, then twice as long after each failure up to 30 seconds, until it is handled or ctx
// is done. It logs each retry with its attempt (WARN) and counts it in
// kafka_consumer_retries_total{consumer="<Name>"}: a count that keeps rising is a message that blocks its
// partition. A message whose handler returns a permanent error is logged (ERROR), counted in
// kafka_consumer_skipped_total{consumer="<Name>"} and committed.
//
// Its log records have the module "kafkaconsumer" and the consumer Name; a record about a message has its
// event, topic, partition and offset too.
type Consumer struct {
	// Name is the "consumer" of the log records of the consumer, and labels its metrics.
	Name string
	// Log is the logger the consumer logs to: nil means slog.Default().
	Log    *slog.Logger
	Reader events.ReaderInterface
	// Handlers by event name. A message whose key has another event name (events.GetEventName) is committed
	// unhandled.
	Handlers map[string]Handler
	// BeforeCommit, when set, is called before each commit, to save what the handlers keep in memory.
	// Its error leaves the batch uncommitted, to commit at the end of the next interval.
	BeforeCommit func() error
	// CommitEvery is the number of handled messages that one commit takes at most: 0 or 1 commits each message.
	CommitEvery int
	// CommitInterval is the longest a handled message waits for its commit: 0 means DefaultCommitInterval.
	CommitInterval time.Duration
}

// Run consumes the messages until ctx is done, then commits those it handled; a message whose retries ctx
// stopped is left uncommitted, to fetch again after a restart. It returns nil then, or io.EOF when the reader
// is closed first.
func (consumer *Consumer) Run(ctx context.Context) error {
	commitEvery := max(consumer.CommitEvery, 1)
	commitInterval := cmp.Or(consumer.CommitInterval, DefaultCommitInterval)
	metrics := newConsumerMetrics(consumer.Name)
	log := cmp.Or(consumer.Log, slog.Default()).With("module", "kafkaconsumer", "consumer", consumer.Name)

	var batch []kafka.Message
	// commitAt is the end of the commit interval of the batch: a batch that is not full is committed then
	var commitAt time.Time
	for ctx.Err() == nil {
		message, err := consumer.fetch(ctx, commitAt)
		if err == nil {
			if consumer.handle(ctx, log, message, metrics) {
				if commitAt.IsZero() {
					commitAt = time.Now().Add(commitInterval)
				}
				batch = append(batch, message)
			}
		} else if errors.Is(err, io.EOF) {
			return err
		} else if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			// a context error is the end of ctx or of the commit interval
			log.Error("fetch failed", "error", err)
		}

		// the batch is committed when it is full, at the end of its interval, and when ctx is done
		if len(batch) != 0 && (len(batch) >= commitEvery || isDue(commitAt) || ctx.Err() != nil) {
			if consumer.commit(log, batch) == nil {
				batch, commitAt = nil, time.Time{}
			} else {
				commitAt = time.Now().Add(commitInterval)
			}
		}
	}

	return nil
}

// Close closes the reader. Close it once Run has returned: Run commits the handled messages when ctx is done,
// which it cannot do with a closed reader. A Run still fetching returns io.EOF.
func (consumer *Consumer) Close() error {
	return consumer.Reader.Close()
}

// fetch fetches the next message; it gives up at commitAt, when that is set.
func (consumer *Consumer) fetch(ctx context.Context, commitAt time.Time) (kafka.Message, error) {
	if commitAt.IsZero() {
		return consumer.Reader.FetchMessage(ctx)
	}
	fetchCtx, cancel := context.WithDeadline(ctx, commitAt)
	defer cancel()
	return consumer.Reader.FetchMessage(fetchCtx)
}

// isDue tells whether the commit interval that ends at commitAt is over.
func isDue(commitAt time.Time) bool {
	return !commitAt.IsZero() && !time.Now().Before(commitAt)
}

// handle hands message to the handler of its event until the handler is done with it: it has handled it,
// or failed with a permanent error. It returns false when ctx is done first: then the message is not to commit.
func (consumer *Consumer) handle(ctx context.Context, log *slog.Logger, message kafka.Message, metrics consumerMetrics) bool {
	eventName := events.GetEventName(message.Key)
	handler := consumer.Handlers[eventName]
	if handler == nil {
		return true
	}

	err := handler(message)
	if err == nil {
		return true
	}

	// A message is logged only after a failure: one handled at once, as most are, makes no logger.
	log = log.With("event", eventName, "topic", message.Topic, "partition", message.Partition, "offset", message.Offset)
	delay := retryDelay
	for attempt := 1; ; attempt++ {
		if errors.Is(err, ErrPermanent) {
			metrics.skipped.Inc()
			log.Error("message skipped", "error", err)
			return true
		}

		if ctx.Err() != nil {
			// no retry on shutdown: the message is fetched again after the restart
			if !errors.Is(err, context.Canceled) {
				log.Warn("message failed, retry after the restart", "attempt", attempt, "error", err)
			}
			return false
		}
		metrics.retries.Inc()
		log.Warn("message failed, retry", "attempt", attempt, "retry_in", delay.String(), "error", err)

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
		delay = min(2*delay, maxRetryDelay)

		if err = handler(message); err == nil {
			log.Info("message handled after retries", "attempt", attempt+1)
			return true
		}
	}
}

// commit commits batch, after BeforeCommit, and logs the commit or its failure.
func (consumer *Consumer) commit(log *slog.Logger, batch []kafka.Message) error {
	var err error
	if consumer.BeforeCommit != nil {
		err = consumer.BeforeCommit()
	}
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), commitTimeout)
		err = consumer.Reader.CommitMessages(ctx, batch...)
		cancel()
	}

	attrs := []any{"messages", len(batch)}
	if len(batch) == 1 {
		attrs = append(attrs, "key", string(batch[0].Key))
	}
	if err != nil {
		log.Error("commit failed", append(attrs, "error", err)...)
		return err
	}
	log.Debug("committed", attrs...)
	return nil
}
