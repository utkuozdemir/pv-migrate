package console_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/utkuozdemir/pv-migrate/internal/console"
)

func TestStatusEnabled(t *testing.T) {
	tests := []struct {
		name           string
		isTerminal     bool
		structuredLogs bool
		term           string
		noColor        string
		want           bool
	}{
		{
			name:       "interactive terminal enabled",
			isTerminal: true,
			term:       "xterm-256color",
			want:       true,
		},
		{
			name:       "NO_COLOR still enables status",
			isTerminal: true,
			term:       "xterm-256color",
			noColor:    "1",
			want:       true,
		},
		{
			name:       "non-terminal disabled",
			isTerminal: false,
			term:       "xterm-256color",
			want:       false,
		},
		{
			name:           "structured logs disabled",
			isTerminal:     true,
			structuredLogs: true,
			term:           "xterm-256color",
			want:           false,
		},
		{
			name:       "TERM=dumb disabled",
			isTerminal: true,
			term:       "dumb",
			want:       false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", tc.term)
			t.Setenv("NO_COLOR", tc.noColor)

			assert.Equal(t, tc.want, console.StatusEnabled(tc.isTerminal, tc.structuredLogs))
		})
	}
}

func TestStatusNilAndContextSafety(t *testing.T) {
	t.Parallel()

	assert.Nil(t, console.NewStatus(nil))
	assert.Nil(t, console.StatusFromContext(context.Background()))

	var nilStatus *console.Status

	assert.NotPanics(t, func() {
		nilStatus.Working("hello")
		nilStatus.Progress(50)
		nilStatus.Idle()
		nilStatus.Finish(context.Background(), nil, "done")
	})

	var buf bytes.Buffer

	st := console.NewStatus(&buf)
	ctx := console.WithStatus(context.Background(), st)
	assert.Same(t, st, console.StatusFromContext(ctx))
}

func TestStatusWireFormatAndOrdering(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer

	st := console.NewStatus(&buf)

	st.Working("Migrating a -> b")

	got := buf.String()
	wantMsg := base64.StdEncoding.EncodeToString([]byte("Migrating a -> b"))
	assert.Equal(t, "\x1b]7501;state=working:app=pv-migrate:msg="+wantMsg+"\x1b\\\x1b]9;4;3\x1b\\", got)

	buf.Reset()
	st.Progress(42)
	assert.Equal(t,
		"\x1b]7501;state=working:app=pv-migrate:progress=42:msg="+wantMsg+"\x1b\\\x1b]9;4;1;42\x1b\\",
		buf.String())

	// Repeated percentage is deduplicated.
	buf.Reset()
	st.Progress(42)
	assert.Empty(t, buf.String())

	// Clamping <0 and >100.
	buf.Reset()
	st.Progress(-10)
	assert.Equal(t,
		"\x1b]7501;state=working:app=pv-migrate:progress=0:msg="+wantMsg+"\x1b\\\x1b]9;4;1;0\x1b\\",
		buf.String())

	buf.Reset()
	st.Progress(150)
	assert.Equal(t,
		"\x1b]7501;state=working:app=pv-migrate:progress=100:msg="+wantMsg+"\x1b\\\x1b]9;4;1;100\x1b\\",
		buf.String())

	// Deduplicated 100 resets on Working, so Progress(100) emits again afterwards.
	buf.Reset()
	st.Working("Retrying")
	assert.Contains(t, buf.String(), "\x1b]9;4;3\x1b\\")
	buf.Reset()
	st.Progress(100)
	assert.NotEmpty(t, buf.String())

	// Idle emits state=idle without msg and clears OSC 9;4.
	buf.Reset()
	st.Idle()
	assert.Equal(t, "\x1b]7501;state=idle:app=pv-migrate\x1b\\\x1b]9;4;0\x1b\\", buf.String())
}

func TestStatusFinishOutcomes(t *testing.T) {
	t.Parallel()

	t.Run("success", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer

		st := console.NewStatus(&buf)
		st.Finish(context.Background(), nil, "All good")

		wantDone := base64.StdEncoding.EncodeToString([]byte("All good"))
		assert.Equal(t, "\x1b]7501;state=done:app=pv-migrate:msg="+wantDone+"\x1b\\\x1b]9;4;0\x1b\\", buf.String())
	})

	t.Run("error clears OSC 9;4 instead of leaving an error bar", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer

		st := console.NewStatus(&buf)
		st.Finish(context.Background(), errors.New("broken\nsecond line"), "All good")

		wantErr := base64.StdEncoding.EncodeToString([]byte("broken"))
		assert.Equal(t, "\x1b]7501;state=error:app=pv-migrate:msg="+wantErr+"\x1b\\\x1b]9;4;0\x1b\\", buf.String())
	})

	t.Run("cancelled overrides error", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		var buf bytes.Buffer

		st := console.NewStatus(&buf)
		st.Finish(ctx, errors.New("context canceled"), "All good")

		assert.Equal(t, "\x1b]7501;state=idle:app=pv-migrate\x1b\\\x1b]9;4;0\x1b\\", buf.String())
	})
}

func TestStatusSanitizesMsg(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer

	st := console.NewStatus(&buf)

	st.Working("\x00\x1b  \n\tfirst\x07\x7f \u0085\u009bline   here  \nsecond line")

	out := buf.String()

	idx7501 := strings.Index(out, "\x1b]7501;")
	idx94 := strings.Index(out, "\x1b]9;4;")

	require.GreaterOrEqual(t, idx7501, 0)
	require.Greater(t, idx94, idx7501, "OSC 7501 must precede OSC 9;4")

	firstSeq, _, ok := strings.Cut(out, "\x1b\\")
	require.True(t, ok)

	body := strings.TrimPrefix(firstSeq, "\x1b]7501;")
	parts := strings.Split(body, ":")
	require.Len(t, parts, 3)
	assert.Equal(t, "state=working", parts[0])
	assert.Equal(t, "app=pv-migrate", parts[1])

	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(parts[2], "msg="))
	require.NoError(t, err)
	assert.Equal(t, "first line here", string(decoded))

	// Invalid UTF-8 and multi-byte rune truncation within 200 bytes.
	buf.Reset()

	invalidAndLong := "prefix " + string([]byte{0xff, 0xfe}) + strings.Repeat("ü", 120)
	st.Finish(context.Background(), nil, invalidAndLong)

	doneFirstSeq, _, ok := strings.Cut(buf.String(), "\x1b\\")
	require.True(t, ok)

	_, b64, ok := strings.Cut(doneFirstSeq, ":msg=")
	require.True(t, ok)

	decodedLong, err := base64.StdEncoding.DecodeString(b64)
	require.NoError(t, err)
	assert.True(t, utf8.Valid(decodedLong))
	assert.LessOrEqual(t, len(decodedLong), 200)
	assert.True(t, strings.HasSuffix(string(decodedLong), "..."))
}

func TestStatusConcurrentWrites(t *testing.T) {
	t.Parallel()

	var buf syncBuffer

	st := console.NewStatus(&buf)

	var wg sync.WaitGroup
	for idx := range 10 {
		wg.Add(1)

		go func(pct int) {
			defer wg.Done()

			st.Working("step")
			st.Progress(pct * 10)
		}(idx)
	}

	wg.Wait()
	st.Finish(context.Background(), nil, "done")

	assert.NotEmpty(t, buf.String())
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (sb *syncBuffer) Write(p []byte) (int, error) {
	sb.mu.Lock()
	defer sb.mu.Unlock()

	return sb.buf.Write(p)
}

func (sb *syncBuffer) String() string {
	sb.mu.Lock()
	defer sb.mu.Unlock()

	return sb.buf.String()
}
