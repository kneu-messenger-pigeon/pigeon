package writer

import (
	"context"
	"io"
	"runtime"
	"sync"
)

const ConnectorPoolSize = 6

type EventLoop struct {
	out                     io.Writer
	connectorsPool          [ConnectorPoolSize]ConnectorInterface
	scoresChangesFeedWriter ScoresChangesFeedWriterInterface
}

// execute runs the connectors and the scores changes feed writer until ctx is done and all of them have returned.
func (eventLoop *EventLoop) execute(ctx context.Context) {
	wg := &sync.WaitGroup{}

	wg.Add(1)
	go func() {
		eventLoop.scoresChangesFeedWriter.execute(ctx)
		wg.Done()
	}()

	wg.Add(len(eventLoop.connectorsPool))
	for _, connector := range eventLoop.connectorsPool {
		go connector.execute(ctx, wg)
	}

	runtime.Gosched()
	wg.Wait()
}
