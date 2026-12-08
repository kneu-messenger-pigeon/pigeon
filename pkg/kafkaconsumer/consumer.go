// Package kafkaconsumer is the consume loop of the Kafka consumers of the services, and the config of their readers.
package kafkaconsumer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/kneu-messenger-pigeon/pigeon/pkg/events"
	"github.com/segmentio/kafka-go"
)

// DefaultCommitInterval is the longest a handled message waits for its commit, unless a consumer sets its own.
const DefaultCommitInterval = time.Minute

// Handler handles a message of the event it is registered for.
type Handler func(message kafka.Message) error

// Consumer fetches the messages of a reader, hands each to the handler of its event and commits them in batches.
type Consumer struct {
	// Name starts the log lines of the consumer.
	Name   string
	Out    io.Writer
	Reader events.ReaderInterface
	// Handlers by event name. A message whose key has another event name (events.GetEventName) is committed
	// unhandled.
	Handlers map[string]Handler
	// BeforeCommit, when set, is called before each commit, to save what the handlers keep in memory.
	// Its error leaves the batch uncommitted.
	BeforeCommit func() error
	// CommitEvery is the number of handled messages that one commit takes at most: 0 or 1 commits each message.
	CommitEvery int
	// CommitInterval is the longest a handled message waits for its commit: 0 means DefaultCommitInterval.
	CommitInterval time.Duration
	// StopOnError makes Run return the first error of a fetch, a handler or a commit instead of logging it.
	StopOnError bool
}

// Run consumes the messages until ctx is done, then commits those it handled; with StopOnError, it stops
// at an error too, and returns it.
func (consumer *Consumer) Run(ctx context.Context) error {
	commitEvery := max(consumer.CommitEvery, 1)
	commitInterval := cmp.Or(consumer.CommitInterval, DefaultCommitInterval)

	var batch []kafka.Message
	// commitAt is the end of the commit interval of the batch: a batch that is not full is committed then
	var commitAt time.Time
	for ctx.Err() == nil {
		message, err := consumer.fetch(ctx, commitAt)
		if err == nil {
			err = consumer.handle(message)
			if err == nil {
				if len(batch) == 0 {
					commitAt = time.Now().Add(commitInterval)
				}
				batch = append(batch, message)
			}
		} else if !consumer.StopOnError && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			// the fetch was stopped by the end of ctx or of the commit interval
			err = nil
		}

		if err != nil && consumer.StopOnError {
			return err
		}
		if err != nil && !errors.Is(err, context.Canceled) {
			consumer.logError(err)
		}

		// the batch is committed when it is full, at the end of its interval, and when ctx is done
		if len(batch) != 0 && (len(batch) >= commitEvery || isDue(commitAt) || ctx.Err() != nil) {
			commitAt = time.Time{}
			if err = consumer.commit(batch); err == nil {
				batch = nil
			} else if consumer.StopOnError {
				return err
			} else {
				consumer.logError(err)
			}
		}
	}

	return nil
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

func (consumer *Consumer) handle(message kafka.Message) error {
	handler := consumer.Handlers[events.GetEventName(message.Key)]
	if handler == nil {
		return nil
	}
	return handler(message)
}

func (consumer *Consumer) commit(batch []kafka.Message) error {
	var err error
	if consumer.BeforeCommit != nil {
		err = consumer.BeforeCommit()
	}
	if err == nil {
		err = consumer.Reader.CommitMessages(context.Background(), batch...)
	}

	// Loki takes the level from the text: a success line must not say "err", a failure is logged by the caller.
	if consumer.CommitEvery <= 1 && len(batch) == 1 {
		if err != nil {
			return fmt.Errorf("commit %s message: %w", batch[0].Key, err)
		}
		_, _ = fmt.Fprintf(consumer.Out, "%s Commit %s message \n", consumer.Name, batch[0].Key)
		return nil
	}

	if err != nil {
		return fmt.Errorf("commit %d messages: %w", len(batch), err)
	}
	_, _ = fmt.Fprintf(consumer.Out, "%s Commit %d messages \n", consumer.Name, len(batch))
	return nil
}

func (consumer *Consumer) logError(err error) {
	_, _ = fmt.Fprintf(consumer.Out, "%s error: %v \n", consumer.Name, err)
}
