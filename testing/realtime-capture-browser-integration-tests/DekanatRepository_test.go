package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestIsConnectionError(t *testing.T) {
	resetByPeer := &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}

	connectionErrors := map[string]error{
		"read tcp: connection reset by peer": resetByPeer,
		"fetch header joined with ErrBadConn": fmt.Errorf("firebirdsql: reading fetch response header: %w",
			errors.Join(resetByPeer, driver.ErrBadConn)),
		"driver: bad connection":  driver.ErrBadConn,
		"attempt timeout":         fmt.Errorf("%w: %w", context.DeadlineExceeded, driver.ErrBadConn),
		"connection refused":      &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED},
		"not wrapped, by message": errors.New("firebirdsql: read tcp 10.0.0.1:1->10.0.0.2:3050: read: connection reset by peer"),
	}
	for name, err := range connectionErrors {
		assert.True(t, isConnectionError(err), name)
	}

	otherErrors := map[string]error{
		"nil":       nil,
		"no rows":   sql.ErrNoRows,
		"sql error": errors.New("Dynamic SQL Error; function RTRIM is not defined; module name or entrypoint could not be found"),
	}
	for name, err := range otherErrors {
		assert.False(t, isConnectionError(err), name)
	}
}

func TestRetryOnConnectionError(t *testing.T) {
	defer func(attempts int, delay time.Duration) {
		dbAttempts, dbRetryDelay = attempts, delay
	}(dbAttempts, dbRetryDelay)
	dbAttempts, dbRetryDelay = 3, time.Millisecond

	resetByPeer := &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}

	t.Run("success after connection errors", func(t *testing.T) {
		calls := 0
		err := retryOnConnectionError("test", func() error {
			calls++
			if calls < 3 {
				return resetByPeer
			}
			return nil
		})
		assert.NoError(t, err)
		assert.Equal(t, 3, calls)
	})

	t.Run("gives up after dbAttempts", func(t *testing.T) {
		calls := 0
		err := retryOnConnectionError("test", func() error {
			calls++
			return resetByPeer
		})
		assert.ErrorIs(t, err, syscall.ECONNRESET)
		assert.Equal(t, 3, calls)
	})

	t.Run("no retry on sql error or no rows", func(t *testing.T) {
		for _, returned := range []error{sql.ErrNoRows, errors.New("function RTRIM is not defined")} {
			calls := 0
			err := retryOnConnectionError("test", func() error {
				calls++
				return returned
			})
			assert.Equal(t, returned, err)
			assert.Equal(t, 1, calls)
		}
	})
}
