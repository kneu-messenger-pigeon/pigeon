package writer

import (
	"bytes"
	"context"
	"github.com/stretchr/testify/assert"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// connectorStub stands in for the connectors started by EventLoop.execute.
// A generated testify mock is not used on purpose: it formats every call argument with fmt, which reads the
// shared *sync.WaitGroup while EventLoop and the other connectors call wg.Add / wg.Done (a data race under -race).
type connectorStub struct {
	executeCount atomic.Int32
	onExecute    func(ctx context.Context)
}

func (stub *connectorStub) execute(ctx context.Context, wg *sync.WaitGroup) {
	defer wg.Done()
	stub.executeCount.Add(1)
	if stub.onExecute != nil {
		stub.onExecute(ctx)
	}
}

func TestEventLoopExecute(t *testing.T) {
	t.Run("EventLoop execute", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		cancellingConnector := &connectorStub{
			onExecute: func(ctx context.Context) {
				// the others run until the context is done: cancel it, as a signal to the process does
				cancel()
				<-ctx.Done()
			},
		}
		connector := &connectorStub{
			onExecute: func(ctx context.Context) {
				select {
				case <-ctx.Done():
				case <-time.After(10 * time.Second):
					t.Error("EventLoop did not pass its context to the connectors")
				}
			},
		}

		connectorPool := [ConnectorPoolSize]ConnectorInterface{cancellingConnector}
		for i := 1; i < ConnectorPoolSize; i++ {
			connectorPool[i] = connector
		}

		scoresChangesFeedWriter := NewMockScoresChangesFeedWriterInterface(t)
		scoresChangesFeedWriter.On("execute", ctx).Return().Once()

		eventloop := EventLoop{
			out:                     &bytes.Buffer{},
			connectorsPool:          connectorPool,
			scoresChangesFeedWriter: scoresChangesFeedWriter,
		}
		eventloop.execute(ctx)

		assert.Equal(t, int32(1), cancellingConnector.executeCount.Load())
		assert.Equal(t, int32(ConnectorPoolSize-1), connector.executeCount.Load())
		scoresChangesFeedWriter.AssertExpectations(t)
	})
}
