package main

import (
	"bytes"
	"context"
	"errors"
	"github.com/stretchr/testify/assert"
	"testing"
	"time"
)

func TestRunComponents(t *testing.T) {
	expectedError := errors.New("too many error")
	waitCtx := func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}

	t.Run("signal", func(t *testing.T) {
		var out bytes.Buffer
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		err := runComponents(ctx, &out, []component{
			{"a", waitCtx},
			{"b", func(ctx context.Context) error { <-ctx.Done(); return nil }},
		})

		assert.NoError(t, err)
		assert.Empty(t, out.String())
	})

	t.Run("failure stops the others", func(t *testing.T) {
		var out bytes.Buffer
		stopped := make(chan struct{})

		err := runComponents(context.Background(), &out, []component{
			{"watcher", func(context.Context) error { return expectedError }},
			{"b", func(ctx context.Context) error { <-ctx.Done(); close(stopped); return ctx.Err() }},
		})

		assert.ErrorIs(t, err, expectedError)
		assert.EqualError(t, err, "watcher: too many error")
		assert.Empty(t, out.String())
		<-stopped
	})

	t.Run("returned nil before the end", func(t *testing.T) {
		var out bytes.Buffer

		err := runComponents(context.Background(), &out, []component{
			{"x", func(context.Context) error { return nil }},
			{"b", waitCtx},
		})

		assert.ErrorIs(t, err, errStopped)
		assert.EqualError(t, err, "x: stopped unexpectedly")
	})

	t.Run("stuck component", func(t *testing.T) {
		previousShutdownTimeout := shutdownTimeout
		shutdownTimeout = 20 * time.Millisecond
		t.Cleanup(func() { shutdownTimeout = previousShutdownTimeout })
		block := make(chan struct{})
		defer close(block)
		var out bytes.Buffer

		err := runComponents(context.Background(), &out, []component{
			{"x", func(context.Context) error { return expectedError }},
			{"stuck", func(context.Context) error { <-block; return nil }},
		})

		assert.ErrorIs(t, err, expectedError)
		assert.Equal(t, "1 component(s) still running after 20ms: exit anyway\n", out.String())
	})

	t.Run("error during shutdown is logged", func(t *testing.T) {
		var out bytes.Buffer

		err := runComponents(context.Background(), &out, []component{
			{"x", func(context.Context) error { return expectedError }},
			{"y", func(ctx context.Context) error { <-ctx.Done(); return errors.New("commit failed") }},
		})

		assert.ErrorIs(t, err, expectedError)
		assert.Equal(t, "y stopped: commit failed\n", out.String())
	})
}
