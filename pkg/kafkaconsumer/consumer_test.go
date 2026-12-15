package kafkaconsumer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/VictoriaMetrics/metrics"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/segmentio/kafka-go"
	"github.com/stretchr/testify/assert"
)

// fetchStep is one fetch of a fakeReader.
type fetchStep func(ctx context.Context) (kafka.Message, error)

// fakeReader fetches its steps in order; after the last one it cancels the run and returns its error.
type fakeReader struct {
	steps      []fetchStep
	cancel     context.CancelFunc
	commitErrs []error
	// blockCommit makes a commit wait for the end of its context
	blockCommit bool
	commits     [][]kafka.Message
	// commitDeadlines are the deadlines of the contexts of the commits, which are not done when the commit starts
	commitDeadlines []time.Time
	calls           []string
	closed          bool
}

func (r *fakeReader) FetchMessage(ctx context.Context) (kafka.Message, error) {
	r.calls = append(r.calls, "fetch")
	if len(r.steps) == 0 {
		r.cancel()
		return kafka.Message{}, ctx.Err()
	}
	step := r.steps[0]
	r.steps = r.steps[1:]
	return step(ctx)
}

func (r *fakeReader) CommitMessages(ctx context.Context, messages ...kafka.Message) error {
	r.calls = append(r.calls, "commit")
	if ctx.Err() == nil {
		deadline, _ := ctx.Deadline()
		r.commitDeadlines = append(r.commitDeadlines, deadline)
	}
	if r.blockCommit {
		<-ctx.Done()
		return ctx.Err()
	}
	var err error
	if len(r.commitErrs) != 0 {
		err, r.commitErrs = r.commitErrs[0], r.commitErrs[1:]
	}
	if err == nil {
		r.commits = append(r.commits, messages)
	}
	return err
}

func (r *fakeReader) ReadMessage(context.Context) (kafka.Message, error) {
	panic("not used")
}

func (r *fakeReader) Close() error {
	r.closed = true
	return nil
}

func message(key string, offset int64) fetchStep {
	return func(context.Context) (kafka.Message, error) {
		return kafka.Message{Topic: "test_topic", Partition: 1, Offset: offset, Key: []byte(key)}, nil
	}
}

func fetchError(err error) fetchStep {
	return func(context.Context) (kafka.Message, error) {
		return kafka.Message{}, err
	}
}

// untilDone blocks the fetch until its context is done: the end of the commit interval, or of the run.
func untilDone(ctx context.Context) (kafka.Message, error) {
	<-ctx.Done()
	return kafka.Message{}, ctx.Err()
}

func offsets(messages []kafka.Message) []int64 {
	result := make([]int64, len(messages))
	for i, m := range messages {
		result[i] = m.Offset
	}
	return result
}

// newTestConsumer returns a consumer of reader with handlers that record the offsets they handle.
func newTestConsumer(reader *fakeReader, out *bytes.Buffer, handled *[]int64, handlerErr func(kafka.Message) error) (*Consumer, context.Context) {
	ctx, cancel := context.WithCancel(context.Background())
	reader.cancel = cancel
	handler := func(m kafka.Message) error {
		*handled = append(*handled, m.Offset)
		if handlerErr != nil {
			return handlerErr(m)
		}
		return nil
	}
	return &Consumer{
		Name:     "test",
		Log:      logging.NewWithoutTime(out),
		Reader:   reader,
		Handlers: map[string]Handler{"Event": handler, "OtherEvent": handler},
	}, ctx
}

func TestConsumerRun(t *testing.T) {
	t.Run("commits full batches, and the rest when ctx is done", func(t *testing.T) {
		out := &bytes.Buffer{}
		var handled []int64
		reader := &fakeReader{steps: []fetchStep{
			message("Event", 1), message("Event", 2), message("Event", 3),
		}}
		consumer, ctx := newTestConsumer(reader, out, &handled, nil)
		consumer.CommitEvery = 2

		assert.NoError(t, consumer.Run(ctx))

		assert.Equal(t, []int64{1, 2, 3}, handled)
		assert.Len(t, reader.commits, 2)
		assert.Equal(t, []int64{1, 2}, offsets(reader.commits[0]))
		assert.Equal(t, []int64{3}, offsets(reader.commits[1]))
		assert.Equal(t,
			`{"level":"DEBUG","msg":"committed","module":"kafkaconsumer","consumer":"test","messages":2}`+"\n"+
				`{"level":"DEBUG","msg":"committed","module":"kafkaconsumer","consumer":"test","messages":1,"key":"Event"}`+"\n",
			out.String(),
		)
	})

	t.Run("keeps a batch whose commit failed, to commit it with the next one", func(t *testing.T) {
		out := &bytes.Buffer{}
		var handled []int64
		reader := &fakeReader{
			steps:      []fetchStep{message("Event", 1), message("Event", 2), message("Event", 3)},
			commitErrs: []error{errors.New("commit failed")},
		}
		consumer, ctx := newTestConsumer(reader, out, &handled, nil)
		consumer.CommitEvery = 2

		assert.NoError(t, consumer.Run(ctx))

		assert.Len(t, reader.commits, 1)
		assert.Equal(t, []int64{1, 2, 3}, offsets(reader.commits[0]))
		assert.Equal(t,
			`{"level":"ERROR","msg":"commit failed","module":"kafkaconsumer","consumer":"test","messages":2,"error":"commit failed"}`+"\n"+
				`{"level":"DEBUG","msg":"committed","module":"kafkaconsumer","consumer":"test","messages":3}`+"\n",
			out.String(),
		)
	})

	t.Run("handles by the event name of the key, and commits other events unhandled", func(t *testing.T) {
		out := &bytes.Buffer{}
		var handled []int64
		reader := &fakeReader{steps: []fetchStep{
			message("Event-1", 1), message("UnknownEvent", 2), message("OtherEvent", 3), message("Event", 4),
		}}
		consumer, ctx := newTestConsumer(reader, out, &handled, nil)
		consumer.CommitEvery = 10

		assert.NoError(t, consumer.Run(ctx))

		assert.Equal(t, []int64{1, 3, 4}, handled)
		assert.Len(t, reader.commits, 1)
		assert.Equal(t, []int64{1, 2, 3, 4}, offsets(reader.commits[0]))
	})

	t.Run("commits each message, named by its key", func(t *testing.T) {
		out := &bytes.Buffer{}
		var handled []int64
		reader := &fakeReader{steps: []fetchStep{message("Event-1", 1), message("Event-2", 2)}}
		consumer, ctx := newTestConsumer(reader, out, &handled, nil)

		assert.NoError(t, consumer.Run(ctx))

		assert.Len(t, reader.commits, 2)
		assert.Equal(t,
			`{"level":"DEBUG","msg":"committed","module":"kafkaconsumer","consumer":"test","messages":1,"key":"Event-1"}`+"\n"+
				`{"level":"DEBUG","msg":"committed","module":"kafkaconsumer","consumer":"test","messages":1,"key":"Event-2"}`+"\n",
			out.String(),
		)
	})

	t.Run("commits a batch at the end of its interval", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			out := &bytes.Buffer{}
			var handled []int64
			reader := &fakeReader{steps: []fetchStep{message("Event", 1), untilDone, message("Event", 2)}}
			consumer, ctx := newTestConsumer(reader, out, &handled, nil)
			consumer.CommitEvery = 10
			consumer.CommitInterval = time.Second

			start := time.Now()
			assert.NoError(t, consumer.Run(ctx))

			assert.Equal(t, time.Second, time.Since(start))
			assert.Len(t, reader.commits, 2)
			assert.Equal(t, []int64{1}, offsets(reader.commits[0]))
			assert.Equal(t, []int64{2}, offsets(reader.commits[1]))
			committed := `{"level":"DEBUG","msg":"committed","module":"kafkaconsumer","consumer":"test","messages":1,"key":"Event"}` + "\n"
			assert.Equal(t, committed+committed, out.String())
		})
	})

	t.Run("commit interval is a minute by default", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			out := &bytes.Buffer{}
			var handled []int64
			reader := &fakeReader{steps: []fetchStep{message("Event", 1), untilDone}}
			consumer, ctx := newTestConsumer(reader, out, &handled, nil)
			consumer.CommitEvery = 10

			start := time.Now()
			assert.NoError(t, consumer.Run(ctx))

			assert.Equal(t, DefaultCommitInterval, time.Since(start))
			assert.Len(t, reader.commits, 1)
		})
	})

	t.Run("calls BeforeCommit before each commit; its error leaves the batch uncommitted", func(t *testing.T) {
		out := &bytes.Buffer{}
		var handled []int64
		reader := &fakeReader{steps: []fetchStep{message("Event", 1), message("Event", 2)}}
		consumer, ctx := newTestConsumer(reader, out, &handled, nil)
		beforeCommitErrs := []error{errors.New("save failed"), nil}
		consumer.BeforeCommit = func() error {
			reader.calls = append(reader.calls, "before commit")
			err := beforeCommitErrs[0]
			beforeCommitErrs = beforeCommitErrs[1:]
			return err
		}

		assert.NoError(t, consumer.Run(ctx))

		assert.Equal(t, []string{"fetch", "before commit", "fetch", "before commit", "commit", "fetch"}, reader.calls)
		assert.Len(t, reader.commits, 1)
		assert.Equal(t, []int64{1, 2}, offsets(reader.commits[0]))
		assert.Equal(t,
			`{"level":"ERROR","msg":"commit failed","module":"kafkaconsumer","consumer":"test","messages":1,"key":"Event","error":"save failed"}`+"\n"+
				`{"level":"DEBUG","msg":"committed","module":"kafkaconsumer","consumer":"test","messages":2}`+"\n",
			out.String(),
		)
	})

	t.Run("logs an error of a fetch, and fetches again", func(t *testing.T) {
		out := &bytes.Buffer{}
		var handled []int64
		reader := &fakeReader{steps: []fetchStep{fetchError(errors.New("fetch failed")), message("Event", 1)}}
		consumer, ctx := newTestConsumer(reader, out, &handled, nil)

		assert.NoError(t, consumer.Run(ctx))

		assert.Equal(t, []int64{1}, handled)
		assert.Equal(t,
			`{"level":"ERROR","msg":"fetch failed","module":"kafkaconsumer","consumer":"test","error":"fetch failed"}`+"\n"+
				`{"level":"DEBUG","msg":"committed","module":"kafkaconsumer","consumer":"test","messages":1,"key":"Event"}`+"\n",
			out.String(),
		)
	})

	t.Run("returns when the reader is closed", func(t *testing.T) {
		out := &bytes.Buffer{}
		var handled []int64
		reader := &fakeReader{steps: []fetchStep{message("Event", 1), fetchError(io.EOF)}}
		consumer, ctx := newTestConsumer(reader, out, &handled, nil)
		consumer.CommitEvery = 10

		assert.ErrorIs(t, consumer.Run(ctx), io.EOF)
		assert.Empty(t, reader.commits)
	})

	t.Run("retries a failed message, with no fetch in between, until it is handled", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			out := &bytes.Buffer{}
			var handled []int64
			failures := 7
			reader := &fakeReader{steps: []fetchStep{message("Event-1", 1), message("Event", 2)}}
			consumer, ctx := newTestConsumer(reader, out, &handled, func(m kafka.Message) error {
				if m.Offset == 1 && failures > 0 {
					failures--
					return errors.New("redis is down")
				}
				return nil
			})
			consumer.Name = "retrying consumer"
			consumer.CommitEvery = 10
			retries := metrics.GetOrCreateCounter(`kafka_consumer_retries_total{consumer="retrying consumer"}`)

			start := time.Now()
			assert.NoError(t, consumer.Run(ctx))

			// 1s, 2s, 4s, 8s, 16s, then the 30s of maxRetryDelay
			assert.Equal(t, (1+2+4+8+16+30+30)*time.Second, time.Since(start))
			assert.Equal(t, []int64{1, 1, 1, 1, 1, 1, 1, 1, 2}, handled)
			assert.Equal(t, []string{"fetch", "fetch", "fetch", "commit"}, reader.calls)
			assert.Equal(t, []int64{1, 2}, offsets(reader.commits[0]))
			assert.Equal(t, uint64(7), retries.Get())

			lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
			assert.Len(t, lines, 9)
			position := `,"event":"Event","topic":"test_topic","partition":1,"offset":1`
			assert.Equal(t,
				`{"level":"WARN","msg":"message failed, retry","module":"kafkaconsumer","consumer":"retrying consumer"`+position+`,"attempt":1,"retry_in":"1s","error":"redis is down"}`,
				lines[0],
			)
			assert.Equal(t,
				`{"level":"WARN","msg":"message failed, retry","module":"kafkaconsumer","consumer":"retrying consumer"`+position+`,"attempt":7,"retry_in":"30s","error":"redis is down"}`,
				lines[6],
			)
			assert.Equal(t, `{"level":"INFO","msg":"message handled after retries","module":"kafkaconsumer","consumer":"retrying consumer"`+position+`,"attempt":8}`, lines[7])
			assert.Equal(t, `{"level":"DEBUG","msg":"committed","module":"kafkaconsumer","consumer":"retrying consumer","messages":2}`, lines[8])
		})
	})

	t.Run("leaves a failed message uncommitted when ctx is done, and commits those before it", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			out := &bytes.Buffer{}
			var handled []int64
			reader := &fakeReader{steps: []fetchStep{message("Event", 1), message("Event", 2), message("Event", 3)}}
			consumer, ctx := newTestConsumer(reader, out, &handled, func(m kafka.Message) error {
				if m.Offset == 2 {
					return errors.New("redis is down")
				}
				return nil
			})
			consumer.CommitEvery = 10
			time.AfterFunc(10*time.Second, reader.cancel)

			assert.NoError(t, consumer.Run(ctx))

			assert.Equal(t, []int64{1, 2, 2, 2, 2}, handled)
			assert.Len(t, reader.commits, 1)
			assert.Equal(t, []int64{1}, offsets(reader.commits[0]))
			// not with the done ctx: with one of its own, which commitTimeout bounds
			assert.Equal(t, []time.Time{time.Now().Add(commitTimeout)}, reader.commitDeadlines)
			assert.Contains(t, out.String(),
				`"offset":2,"attempt":4,"retry_in":"8s","error":"redis is down"}`+"\n"+
					`{"level":"DEBUG","msg":"committed","module":"kafkaconsumer","consumer":"test","messages":1,"key":"Event"}`+"\n",
			)
		})
	})

	t.Run("does not retry on shutdown", func(t *testing.T) {
		testCases := map[string]struct {
			err      error
			expected string
		}{
			"logs the error": {
				err:      errors.New("redis is down"),
				expected: `{"level":"WARN","msg":"message failed, retry after the restart","module":"kafkaconsumer","consumer":"test","event":"Event","topic":"test_topic","partition":1,"offset":1,"attempt":1,"error":"redis is down"}` + "\n",
			},
			"but the cancel of the shutdown": {
				err: context.Canceled,
			},
		}
		for name, testCase := range testCases {
			t.Run(name, func(t *testing.T) {
				out := &bytes.Buffer{}
				var handled []int64
				reader := &fakeReader{steps: []fetchStep{message("Event", 1)}}
				consumer, ctx := newTestConsumer(reader, out, &handled, func(kafka.Message) error {
					reader.cancel()
					return testCase.err
				})

				assert.NoError(t, consumer.Run(ctx))

				assert.Equal(t, []int64{1}, handled)
				assert.Empty(t, reader.commits)
				assert.Equal(t, testCase.expected, out.String())
			})
		}
	})
	t.Run("skips a message with a permanent error", func(t *testing.T) {
		out := &bytes.Buffer{}
		var handled []int64
		reader := &fakeReader{steps: []fetchStep{message("Event", 1), message("Event", 2)}}
		consumer, ctx := newTestConsumer(reader, out, &handled, func(m kafka.Message) error {
			if m.Offset == 1 {
				return Permanent(errors.New("lesson not found"))
			}
			return nil
		})
		consumer.Name = "skipping consumer"
		consumer.CommitEvery = 10
		skipped := metrics.GetOrCreateCounter(`kafka_consumer_skipped_total{consumer="skipping consumer"}`)
		retries := metrics.GetOrCreateCounter(`kafka_consumer_retries_total{consumer="skipping consumer"}`)

		assert.NoError(t, consumer.Run(ctx))

		assert.Equal(t, []int64{1, 2}, handled)
		assert.Equal(t, []int64{1, 2}, offsets(reader.commits[0]))
		assert.Equal(t, uint64(1), skipped.Get())
		assert.Zero(t, retries.Get())
		assert.Equal(t,
			`{"level":"ERROR","msg":"message skipped","module":"kafkaconsumer","consumer":"skipping consumer","event":"Event","topic":"test_topic","partition":1,"offset":1,"error":"lesson not found"}`+"\n"+
				`{"level":"DEBUG","msg":"committed","module":"kafkaconsumer","consumer":"skipping consumer","messages":2}`+"\n",
			out.String(),
		)
	})

	t.Run("commits a batch whose commit failed at the end of the next interval", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			out := &bytes.Buffer{}
			var handled []int64
			reader := &fakeReader{
				steps:      []fetchStep{message("Event", 1), untilDone, untilDone},
				commitErrs: []error{errors.New("commit failed")},
			}
			consumer, ctx := newTestConsumer(reader, out, &handled, nil)
			consumer.CommitEvery = 10
			consumer.CommitInterval = time.Second

			start := time.Now()
			assert.NoError(t, consumer.Run(ctx))

			assert.Equal(t, 2*time.Second, time.Since(start))
			assert.Equal(t, []int64{1}, offsets(reader.commits[0]))
			assert.Equal(t,
				`{"level":"ERROR","msg":"commit failed","module":"kafkaconsumer","consumer":"test","messages":1,"key":"Event","error":"commit failed"}`+"\n"+
					`{"level":"DEBUG","msg":"committed","module":"kafkaconsumer","consumer":"test","messages":1,"key":"Event"}`+"\n",
				out.String(),
			)
		})
	})

	t.Run("gives up a commit after commitTimeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			out := &bytes.Buffer{}
			var handled []int64
			reader := &fakeReader{steps: []fetchStep{message("Event", 1)}, blockCommit: true}
			consumer, ctx := newTestConsumer(reader, out, &handled, nil)

			start := time.Now()
			assert.NoError(t, consumer.Run(ctx))

			// the commit after the message, then the one when ctx is done
			assert.Equal(t, 2*commitTimeout, time.Since(start))
			failed := `{"level":"ERROR","msg":"commit failed","module":"kafkaconsumer","consumer":"test","messages":1,"key":"Event","error":"context deadline exceeded"}` + "\n"
			assert.Equal(t, failed+failed, out.String())
		})
	})
}

func TestConsumerRunLogsToTheDefaultLogger(t *testing.T) {
	out := &bytes.Buffer{}
	defaultLogger := slog.Default()
	slog.SetDefault(logging.NewWithoutTime(out))
	defer slog.SetDefault(defaultLogger)

	var handled []int64
	reader := &fakeReader{steps: []fetchStep{message("Event", 1)}}
	consumer, ctx := newTestConsumer(reader, &bytes.Buffer{}, &handled, nil)
	consumer.Log = nil

	assert.NoError(t, consumer.Run(ctx))

	assert.Equal(t,
		`{"level":"DEBUG","msg":"committed","module":"kafkaconsumer","consumer":"test","messages":1,"key":"Event"}`+"\n",
		out.String(),
	)
}

func TestConsumerClose(t *testing.T) {
	reader := &fakeReader{}
	consumer := Consumer{Reader: reader}

	assert.NoError(t, consumer.Close())
	assert.True(t, reader.closed)
}
