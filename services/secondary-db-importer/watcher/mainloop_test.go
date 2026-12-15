package watcher

import (
	"bytes"
	"context"
	"errors"
	"github.com/kneu-messenger-pigeon/pigeon/pkg/logging"
	"github.com/stretchr/testify/assert"
	"strings"
	"testing"
	"time"
)

func TestMainLoop(t *testing.T) {
	t.Run("ThreeSuccessIterations", func(t *testing.T) {
		config := Config{
			StorageFile:       "dummy",
			PauseAfterSuccess: 0,
			PauseAfterError:   0,
			ErrorCountToBreak: 3,
		}

		wantExecutedCount := 3
		functionExecutedCount := 0

		executeIteration := func() error {
			functionExecutedCount++
			if functionExecutedCount >= wantExecutedCount {
				return BreakLoopError
			}
			return nil
		}

		var out bytes.Buffer
		err := runMainLoop(context.Background(), config, logging.NewWithoutTime(&out), executeIteration)
		output := out.String()

		assert.Equal(t, strings.Repeat(`{"level":"DEBUG","msg":"check done","next_in":"0s"}`+"\n", 2), output)
		assert.Equalf(
			t, wantExecutedCount, functionExecutedCount,
			"Iteration Function is not executed expected amount times: %q, want %q",
			functionExecutedCount, wantExecutedCount,
		)
		assert.ErrorIsf(
			t, err, BreakLoopError,
			"Expected for BreakLoop, got %s.", err,
		)
	})

	t.Run("ThreeErrorIterationsAndBreak", func(t *testing.T) {
		config := Config{
			StorageFile:       "dummy",
			PauseAfterSuccess: 0,
			PauseAfterError:   0,
			ErrorCountToBreak: 3,
		}

		maxExecutedCount := 5
		expectedExecutedCount := config.ErrorCountToBreak
		functionExecutedCount := 0

		executeIteration := func() error {
			functionExecutedCount++
			if functionExecutedCount >= maxExecutedCount {
				return BreakLoopError
			}
			return errors.New("dummy error")
		}

		var out bytes.Buffer
		err := runMainLoop(context.Background(), config, logging.NewWithoutTime(&out), executeIteration)

		output := out.String()

		assert.Equalf(
			t, expectedExecutedCount, functionExecutedCount,
			"Iteration Function is not executed expected amount times: %q, want %q",
			functionExecutedCount, expectedExecutedCount,
		)
		assert.ErrorIs(
			t, err, TooManyError,
			"Expected forTooManyError, got %d.", err,
		)

		assert.Equal(t,
			`{"level":"WARN","msg":"check failed, retry","failures":1,"retry_in":"0s","error":"dummy error"}`+"\n"+
				`{"level":"WARN","msg":"check failed, retry","failures":2,"retry_in":"0s","error":"dummy error"}`+"\n"+
				`{"level":"ERROR","msg":"too many failed checks in a row, stop","failures":3,"error":"dummy error"}`+"\n",
			output,
		)
	})

	t.Run("PauseOnSuccess", func(t *testing.T) {
		config := Config{
			StorageFile:       "dummy",
			PauseAfterSuccess: 100 * time.Microsecond,
			PauseAfterError:   0,
			ErrorCountToBreak: 3,
		}

		maxExecutedCount := 3
		expectedExecutedCount := maxExecutedCount
		functionExecutedCount := 0

		executeIteration := func() error {
			functionExecutedCount++
			if functionExecutedCount >= maxExecutedCount {
				return BreakLoopError
			}
			return nil
		}

		var out bytes.Buffer

		start := time.Now()
		err := runMainLoop(context.Background(), config, logging.NewWithoutTime(&out), executeIteration)
		executionTime := time.Since(start)

		assert.Equalf(
			t, expectedExecutedCount, functionExecutedCount,
			"Iteration Function is not executed expected amount times: %q, want %q",
			functionExecutedCount, expectedExecutedCount,
		)
		assert.ErrorIs(t, err, BreakLoopError, "Expected for BreakLoopError, got %s.", err)

		expectedExecutionTime := config.PauseAfterSuccess * time.Duration(maxExecutedCount-1)
		assert.Greaterf(
			t, executionTime, expectedExecutionTime,
			"Success pause is not applied: Expect for execution greater that %s, actual exectution time: %s",
			expectedExecutionTime, executionTime,
		)
	})

	t.Run("PauseOnError", func(t *testing.T) {
		config := Config{
			StorageFile:       "dummy",
			PauseAfterSuccess: 0,
			PauseAfterError:   100 * time.Microsecond,
			ErrorCountToBreak: 3,
		}

		maxExecutedCount := 3
		expectedExecutedCount := maxExecutedCount
		functionExecutedCount := 0

		executeIteration := func() error {
			functionExecutedCount++
			if functionExecutedCount >= maxExecutedCount {
				return BreakLoopError
			}
			return errors.New("dummy error")
		}

		var out bytes.Buffer

		start := time.Now()
		err := runMainLoop(context.Background(), config, logging.NewWithoutTime(&out), executeIteration)

		executionTime := time.Since(start)

		assert.Equalf(
			t, expectedExecutedCount, functionExecutedCount,
			"Iteration Function is not executed expected amount times: %q, want %q",
			functionExecutedCount, expectedExecutedCount,
		)
		assert.ErrorIs(t, err, BreakLoopError, "Expected for ExitCodeLoopIsBroken, got %d.", err)

		expectedExecutionTime := config.PauseAfterError * time.Duration(maxExecutedCount-1)

		assert.Greaterf(
			t, executionTime, expectedExecutionTime,
			"Success pause is not applied: Expect for execution greater that %s, actual exectution time: %s",
			expectedExecutionTime, executionTime,
		)
	})

	t.Run("Cancelled", func(t *testing.T) {
		config := Config{
			StorageFile:       "dummy",
			PauseAfterSuccess: 3 * time.Second,
			PauseAfterError:   0,
			ErrorCountToBreak: 3,
		}

		maxExecutedCount := 2
		expectedExecutedCount := 1
		functionExecutedCount := 0

		executeIteration := func() error {
			functionExecutedCount++
			if functionExecutedCount >= maxExecutedCount {
				return BreakLoopError
			}
			return nil
		}

		var out bytes.Buffer

		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			time.Sleep(time.Microsecond * 50)
			cancel()
		}()

		err := runMainLoop(ctx, config, logging.NewWithoutTime(&out), executeIteration)

		assert.Equalf(
			t, expectedExecutedCount, functionExecutedCount,
			"Iteration Function is not executed expected amount times: %q, want %q",
			functionExecutedCount, expectedExecutedCount,
		)
		assert.NoError(t, err, "Not expected error %s.", err)

		assert.Contains(t, out.String(), `{"level":"INFO","msg":"stopped"}`+"\n")
	})
}
