package progresslog_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/utkuozdemir/pv-migrate/internal/console"
	"github.com/utkuozdemir/pv-migrate/internal/progresslog"
)

func TestLoggerRetriesAfterStreamEOF(t *testing.T) {
	t.Parallel()

	var streamCalls atomic.Int32

	var parsedLines atomic.Int32

	logger := progresslog.NewLogger(progresslog.LoggerOptions{
		Writer: io.Discard,
		LogStreamFunc: func(context.Context) (io.ReadCloser, error) {
			if streamCalls.Add(1) == 1 {
				return io.NopCloser(strings.NewReader("")), nil
			}

			return io.NopCloser(strings.NewReader("progress\n")), nil
		},
		ParseLineFunc: func(string) (progresslog.Update, error) {
			parsedLines.Add(1)

			return progresslog.Update{Transferred: 1, Total: 1, Percentage: 100}, nil
		},
	})

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	done := make(chan error, 1)

	go func() {
		done <- logger.Start(ctx, slog.New(slog.DiscardHandler))
	}()

	require.Eventually(t, func() bool {
		return streamCalls.Load() >= 2 && parsedLines.Load() >= 1
	}, time.Second, 25*time.Millisecond)

	require.NoError(t, logger.MarkAsComplete(ctx))
	require.NoError(t, <-done)
}

// TestLoggerSaysWhatWasCopiedWithoutABar pins that the copied-data record does
// not depend on a bar being drawn, so a JSON or redirected run gets it too.
func TestLoggerSaysWhatWasCopiedWithoutABar(t *testing.T) {
	t.Parallel()

	var parsedLines atomic.Int32

	logger := progresslog.NewLogger(progresslog.LoggerOptions{
		Writer: io.Discard,
		LogStreamFunc: func(context.Context) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("progress\n")), nil
		},
		ParseLineFunc: func(string) (progresslog.Update, error) {
			parsedLines.Add(1)

			return progresslog.Update{Transferred: 2048, Total: 2048, Percentage: 100}, nil
		},
	})

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	done := make(chan error, 1)

	go func() {
		done <- logger.Start(ctx, slog.New(slog.DiscardHandler))
	}()

	require.Eventually(t, func() bool { return parsedLines.Load() >= 1 }, time.Second, 25*time.Millisecond)
	require.NoError(t, logger.MarkAsComplete(ctx))
	require.NoError(t, <-done)

	var buf bytes.Buffer

	logger.LogCopied(slog.New(slog.NewJSONHandler(&buf, nil)))

	assert.Contains(t, buf.String(), `"msg":"📂 Copied data","transferred":"2.0KiB"`)
}

func TestLoggerReportsMonotonicTerminalStatusProgress(t *testing.T) {
	t.Parallel()

	var statusBuf bytes.Buffer

	status := console.NewStatus(&statusBuf)
	status.Working("Copying")
	statusBuf.Reset()

	var parsedLines atomic.Int32

	lines := "line1\nline2\nline3\nline4\n"
	updates := map[string]progresslog.Update{
		"line1": {Transferred: 500, Total: 2000, Percentage: 25},
		"line2": {Transferred: 300, Total: 2000, Percentage: 15},
		"line3": {Transferred: 1500, Total: 2000, Percentage: 75},
		"line4": {Transferred: 2000, Total: 2000, Percentage: 100},
	}

	logger := progresslog.NewLogger(progresslog.LoggerOptions{
		Writer: io.Discard,
		LogStreamFunc: func(context.Context) (io.ReadCloser, error) {
			if parsedLines.Load() == 0 {
				return io.NopCloser(strings.NewReader(lines)), nil
			}

			return io.NopCloser(strings.NewReader("")), nil
		},
		ParseLineFunc: func(line string) (progresslog.Update, error) {
			update, ok := updates[line]
			if !ok {
				return progresslog.Update{}, assert.AnError
			}

			parsedLines.Add(1)

			return update, nil
		},
	})

	runStreamToCompletion(t, status, logger, &parsedLines, 4)

	out := statusBuf.String()
	assert.Contains(t, out, "progress=25:")
	assert.NotContains(t, out, "progress=15:")
	assert.Contains(t, out, "progress=75:")
	assert.Contains(t, out, "progress=99:")
	assert.Contains(t, out, "progress=100:")
	assert.Contains(t, out, "\x1b]9;4;1;25\x1b\\")
	assert.Contains(t, out, "\x1b]9;4;1;99\x1b\\")
	assert.Contains(t, out, "\x1b]9;4;1;100\x1b\\")
}

func TestLoggerWithoutStatusInContextEmitsNoStatusSequences(t *testing.T) {
	t.Parallel()

	var (
		parsedLines atomic.Int32
		outBuf      bytes.Buffer
	)

	logger := progresslog.NewLogger(progresslog.LoggerOptions{
		Writer:          &outBuf,
		ShowProgressBar: true,
		LogStreamFunc: func(context.Context) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("progress\n")), nil
		},
		ParseLineFunc: func(string) (progresslog.Update, error) {
			parsedLines.Add(1)

			return progresslog.Update{Transferred: 1024, Total: 1024, Percentage: 100}, nil
		},
	})

	runStreamToCompletion(t, nil, logger, &parsedLines, 1)

	assert.NotEmpty(t, outBuf.String())
	assert.NotContains(t, outBuf.String(), "\x1b]7501;")
	assert.NotContains(t, outBuf.String(), "\x1b]9;4;")
}

func TestLoggerZeroProgressCompletionEmitsNoStatusProgress(t *testing.T) {
	t.Parallel()

	var statusBuf bytes.Buffer

	status := console.NewStatus(&statusBuf)
	status.Working("Copying")
	statusBuf.Reset()

	var streamCalls atomic.Int32

	logger := progresslog.NewLogger(progresslog.LoggerOptions{
		Writer: io.Discard,
		LogStreamFunc: func(context.Context) (io.ReadCloser, error) {
			streamCalls.Add(1)

			return io.NopCloser(strings.NewReader("non-progress line\n")), nil
		},
		ParseLineFunc: func(string) (progresslog.Update, error) {
			return progresslog.Update{}, assert.AnError
		},
	})

	runStreamToCompletion(t, status, logger, &streamCalls, 1)

	assert.Empty(t, statusBuf.String())
}

func runStreamToCompletion(
	t *testing.T,
	status *console.Status,
	logger *progresslog.Logger,
	parsedLines *atomic.Int32,
	wantCount int32,
) {
	t.Helper()

	ctx := t.Context()
	if status != nil {
		ctx = console.WithStatus(ctx, status)
	}

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	done := make(chan error, 1)

	go func() {
		done <- logger.Start(ctx, slog.New(slog.DiscardHandler))
	}()

	require.Eventually(t, func() bool { return parsedLines.Load() >= wantCount }, time.Second, 25*time.Millisecond)
	require.NoError(t, logger.MarkAsComplete(ctx))
	require.NoError(t, <-done)

	logger.FinishBar(slog.New(slog.DiscardHandler))
}
