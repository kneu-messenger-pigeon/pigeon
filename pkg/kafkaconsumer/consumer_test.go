package kafkaconsumer

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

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
	commits    [][]kafka.Message
	calls      []string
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

func (r *fakeReader) CommitMessages(_ context.Context, messages ...kafka.Message) error {
	r.calls = append(r.calls, "commit")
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
		Out:      out,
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
		assert.Equal(t, "test Commit 2 messages \ntest Commit 1 messages \n", out.String())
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
		assert.Equal(t, "test error: commit 2 messages: commit failed \ntest Commit 3 messages \n", out.String())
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
		assert.Equal(t, "test Commit Event-1 message \ntest Commit Event-2 message \n", out.String())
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
			assert.Equal(t, "test Commit 1 messages \ntest Commit 1 messages \n", out.String())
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
		assert.Equal(t, "test error: commit Event message: save failed \ntest Commit 2 messages \n", out.String())
	})

	t.Run("logs the errors of a fetch, a handler and a commit", func(t *testing.T) {
		out := &bytes.Buffer{}
		var handled []int64
		reader := &fakeReader{
			steps:      []fetchStep{fetchError(errors.New("fetch failed")), message("Event", 1), message("Event", 2)},
			commitErrs: []error{errors.New("commit failed")},
		}
		consumer, ctx := newTestConsumer(reader, out, &handled, func(m kafka.Message) error {
			if m.Offset == 2 {
				return errors.New("handler failed")
			}
			return nil
		})

		assert.NoError(t, consumer.Run(ctx))

		assert.Equal(t, []int64{1, 2}, handled)
		assert.Equal(t,
			"test error: fetch failed \n"+
				"test error: commit Event message: commit failed \n"+
				"test error: handler failed \n"+
				"test Commit Event message \n",
			out.String(),
		)
		assert.Len(t, reader.commits, 1)
		assert.Equal(t, []int64{1}, offsets(reader.commits[0]))
	})

	t.Run("does not log a canceled handler", func(t *testing.T) {
		out := &bytes.Buffer{}
		var handled []int64
		reader := &fakeReader{steps: []fetchStep{message("Event", 1)}}
		consumer, ctx := newTestConsumer(reader, out, &handled, func(kafka.Message) error {
			return context.Canceled
		})

		assert.NoError(t, consumer.Run(ctx))

		assert.Empty(t, out.String())
		assert.Empty(t, reader.commits)
	})

	t.Run("stops on error", func(t *testing.T) {
		expectedError := errors.New("expected error")
		testCases := map[string]struct {
			reader     *fakeReader
			handlerErr error
			expected   string
		}{
			"of a fetch": {
				reader:   &fakeReader{steps: []fetchStep{fetchError(expectedError)}},
				expected: "expected error",
			},
			"of a handler": {
				reader:     &fakeReader{steps: []fetchStep{message("Event", 1)}},
				handlerErr: expectedError,
				expected:   "expected error",
			},
			"of a commit": {
				reader:   &fakeReader{steps: []fetchStep{message("Event", 1)}, commitErrs: []error{expectedError}},
				expected: "commit Event message: expected error",
			},
		}
		for name, testCase := range testCases {
			t.Run(name, func(t *testing.T) {
				out := &bytes.Buffer{}
				var handled []int64
				consumer, ctx := newTestConsumer(testCase.reader, out, &handled, func(kafka.Message) error {
					return testCase.handlerErr
				})
				consumer.StopOnError = true

				err := consumer.Run(ctx)

				assert.ErrorIs(t, err, expectedError)
				assert.EqualError(t, err, testCase.expected)
				assert.NotContains(t, strings.ToLower(out.String()), "err")
			})
		}
	})
}
