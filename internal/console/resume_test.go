package console

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type protocolVectorCase struct {
	name       string
	pid        int
	registerTS int64
	clearTS    int64
	argv       []string
	cwd        string
	authValue  string
	wantReg    string
	wantClear  string
}

func protocolVectorCases() []protocolVectorCase {
	return []protocolVectorCase{
		{
			name:       "simple invocation",
			pid:        4242,
			registerTS: 1700000000,
			clearTS:    1700000042,
			argv:       []string{"pv-migrate", "status", "op-123", "-f"},
			cwd:        "/work/project",
			authValue:  "session-secret-alpha",
			wantReg: "\x1b]7577;pid=4242:ts=1700000000:" +
				"argv=WyJwdi1taWdyYXRlIiwic3RhdHVzIiwib3AtMTIzIiwiLWYiXQ==:" +
				"cwd=L3dvcmsvcHJvamVjdA==:" +
				"mac=ddeff5484e678f32ff58d9696247f14d34f1a1d03755fd4eb3400493dd7deb33\x1b\\",
			wantClear: "\x1b]7577;clear=1:pid=4242:ts=1700000042:" +
				"mac=9b8d83981acbad156b19d0eaa6083fe1b5f5364aa26d6d975e5ca5145d1a06ad\x1b\\",
		},
		{
			name:       "paths with spaces, colons and unicode",
			pid:        9001,
			registerTS: 1700000100,
			clearTS:    1700000200,
			argv: []string{
				"/usr/local/bin/kubectl-pv_migrate",
				"status",
				"my-op",
				"-f",
				"--kubeconfig",
				"/tmp/my configs/café kubeconfig",
				"--context",
				"prod:eu-west",
				"--namespace",
				"team-α",
			},
			cwd:       "/Users/alice/my projects/café 日本語",
			authValue: "token-with:colon-and-é",
			wantReg: "\x1b]7577;pid=9001:ts=1700000100:" +
				"argv=WyIvdXNyL2xvY2FsL2Jpbi9rdWJlY3RsLXB2X21pZ3JhdGUiLCJzdGF0dXMiLCJteS1vcCIsIi1m" +
				"IiwiLS1rdWJlY29uZmlnIiwiL3RtcC9teSBjb25maWdzL2NhZsOpIGt1YmVjb25maWciLCItLWNvbnRl" +
				"eHQiLCJwcm9kOmV1LXdlc3QiLCItLW5hbWVzcGFjZSIsInRlYW0tzrEiXQ==:" +
				"cwd=L1VzZXJzL2FsaWNlL215IHByb2plY3RzL2NhZsOpIOaXpeacrOiqng==:" +
				"mac=17bc7e6060d5d29014ca96175f74e695c78db17bc546cc7fe4de48e7f0fec323\x1b\\",
			wantClear: "\x1b]7577;clear=1:pid=9001:ts=1700000200:" +
				"mac=608235a95e05925aa2f9c7f1576554fc1d6e05ea79b18a1af724f2dffe3384cd\x1b\\",
		},
	}
}

func TestStatusRegisterResume_ProtocolVectors(t *testing.T) {
	t.Parallel()

	for _, tc := range protocolVectorCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			writer := &recordingWriter{}
			status := NewStatus(writer)
			times := []int64{tc.registerTS, tc.clearTS}
			callIdx := 0

			clearResume := status.registerResume(tc.argv, resumeEnv{
				token: tc.authValue,
				pid:   tc.pid,
				cwd:   func() (string, error) { return tc.cwd, nil },
				now: func() time.Time {
					ts := times[callIdx]
					callIdx++

					return time.Unix(ts, 0)
				},
			})

			writes := writer.snapshot()
			require.Len(t, writes, 1, "registration must emit a single write")
			assert.Equal(t, tc.wantReg, writes[0])
			assert.NotContains(t, writes[0], tc.authValue)
			assertValidRegisterFrame(t, writes[0], tc.authValue, tc.pid, tc.registerTS, tc.argv, tc.cwd)

			// Calling cleanup twice must emit only one clear report with a fresh timestamp.
			clearResume()
			clearResume()

			writes = writer.snapshot()
			require.Len(t, writes, 2, "idempotent cleanup must emit exactly one clear write")
			assert.Equal(t, tc.wantClear, writes[1])
			assert.NotContains(t, writes[1], tc.authValue)
			assertValidClearFrame(t, writes[1], tc.authValue, tc.pid, tc.clearTS)
		})
	}
}

func TestStatusRegisterResume_NoOpCases(t *testing.T) {
	t.Parallel()

	baseArgv := []string{"pv-migrate", "status", "op-1", "-f"}
	baseEnv := func(authValue string, cwdFn func() (string, error)) resumeEnv {
		return resumeEnv{
			token: authValue,
			pid:   100,
			cwd:   cwdFn,
			now:   func() time.Time { return time.Unix(1700000000, 0) },
		}
	}
	okCwd := func() (string, error) { return "/work", nil }

	tests := []struct {
		name      string
		nilStatus bool
		argv      []string
		env       resumeEnv
	}{
		{name: "nil status", nilStatus: true, argv: baseArgv, env: baseEnv("auth-value", okCwd)},
		{name: "empty token", argv: baseArgv, env: baseEnv("", okCwd)},
		{name: "empty argv", argv: nil, env: baseEnv("auth-value", okCwd)},
		{name: "empty executable name", argv: []string{"", "status", "op-1", "-f"}, env: baseEnv("auth-value", okCwd)},
		{
			name: "unavailable working directory",
			argv: baseArgv,
			env:  baseEnv("auth-value", func() (string, error) { return "", os.ErrNotExist }),
		},
		{
			name: "empty working directory",
			argv: baseArgv,
			env:  baseEnv("auth-value", func() (string, error) { return "", nil }),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			writer := &recordingWriter{}

			var status *Status

			if !tc.nilStatus {
				status = NewStatus(writer)
			}

			assert.NotPanics(t, func() {
				clearResume := status.registerResume(tc.argv, tc.env)
				clearResume()
				clearResume()
			})

			assert.Empty(t, writer.snapshot())
		})
	}
}

func TestStatusRegisterResume_EnvToken(t *testing.T) {
	t.Run("empty env var emits nothing", func(t *testing.T) {
		t.Setenv(osc7577EnvVar, "")

		writer := &recordingWriter{}
		status := NewStatus(writer)

		clearResume := status.RegisterResume([]string{"pv-migrate", "status", "op-1", "-f"})
		clearResume()

		assert.Empty(t, writer.snapshot())
	})

	t.Run("configured env var registers and clears once", func(t *testing.T) {
		const authValue = "env-auth-value-xyz"

		t.Setenv(osc7577EnvVar, authValue)

		wantCwd, err := os.Getwd()
		require.NoError(t, err)

		writer := &recordingWriter{}
		status := NewStatus(writer)
		argv := []string{"pv-migrate", "status", "op-1", "-f"}

		clearResume := status.RegisterResume(argv)
		writes := writer.snapshot()
		require.Len(t, writes, 1)
		assert.NotContains(t, writes[0], authValue)

		fields := verifyAndParseOSC7577(t, writes[0], authValue)
		assert.Equal(t, strconv.Itoa(os.Getpid()), fields["pid"])
		assert.Equal(t, argv, decodeArgvField(t, fields["argv"]))
		assert.Equal(t, wantCwd, decodeBase64Field(t, fields["cwd"]))

		clearResume()
		clearResume()

		writes = writer.snapshot()
		require.Len(t, writes, 2)
		assert.NotContains(t, writes[1], authValue)

		clearFields := verifyAndParseOSC7577(t, writes[1], authValue)
		assert.Equal(t, "1", clearFields["clear"])
		assert.Equal(t, strconv.Itoa(os.Getpid()), clearFields["pid"])
	})
}

func TestStatusRegisterResume_ConcurrentClearAndStatusWrites(t *testing.T) {
	t.Parallel()

	writer := &recordingWriter{}
	status := NewStatus(writer)

	clearResume := status.registerResume([]string{"pv-migrate", "status", "op-1", "-f"}, resumeEnv{
		token: "concurrent-auth",
		pid:   777,
		cwd:   func() (string, error) { return "/work", nil },
		now:   func() time.Time { return time.Unix(1700000500, 0) },
	})

	var wg sync.WaitGroup
	for idx := range 10 {
		wg.Go(func() {
			status.Progress(idx * 10)
			clearResume()
		})
	}

	wg.Wait()

	regCount := 0
	clearCount := 0

	for _, write := range writer.snapshot() {
		switch {
		case strings.HasPrefix(write, osc7577Prefix):
			assert.True(t, strings.HasSuffix(write, oscST))

			if strings.Contains(write, "clear=1") {
				clearCount++
			} else {
				regCount++
			}
		case strings.HasPrefix(write, osc7501Prefix):
			assert.True(t, strings.HasSuffix(write, oscST))
			assert.Contains(t, write, osc94Prefix)
		default:
			t.Fatalf("unexpected write frame: %q", write)
		}
	}

	assert.Equal(t, 1, regCount)
	assert.Equal(t, 1, clearCount)
}

func TestStatusRegisterResume_WriterErrorIgnored(t *testing.T) {
	t.Parallel()

	writer := &failingWriter{}
	status := NewStatus(writer)

	assert.NotPanics(t, func() {
		clearResume := status.registerResume([]string{"pv-migrate", "status", "op-1", "-f"}, resumeEnv{
			token: "writer-err-auth",
			pid:   888,
			cwd:   func() (string, error) { return "/work", nil },
			now:   func() time.Time { return time.Unix(1700000600, 0) },
		})
		clearResume()
		clearResume()
	})

	assert.Equal(t, int32(2), writer.calls.Load())
}

func assertValidRegisterFrame(
	t *testing.T, frame, authValue string, wantPID int, wantTS int64, wantArgv []string, wantCwd string,
) {
	t.Helper()

	fields := verifyAndParseOSC7577(t, frame, authValue)
	assert.Equal(t, strconv.Itoa(wantPID), fields["pid"])
	assert.Equal(t, strconv.FormatInt(wantTS, 10), fields["ts"])
	assert.Equal(t, wantArgv, decodeArgvField(t, fields["argv"]))
	assert.Equal(t, wantCwd, decodeBase64Field(t, fields["cwd"]))
}

func assertValidClearFrame(t *testing.T, frame, authValue string, wantPID int, wantTS int64) {
	t.Helper()

	fields := verifyAndParseOSC7577(t, frame, authValue)
	assert.Equal(t, "1", fields["clear"])
	assert.Equal(t, strconv.Itoa(wantPID), fields["pid"])
	assert.Equal(t, strconv.FormatInt(wantTS, 10), fields["ts"])
	assert.NotContains(t, fields, "argv")
	assert.NotContains(t, fields, "cwd")
}

func verifyAndParseOSC7577(t *testing.T, frame, authValue string) map[string]string {
	t.Helper()

	require.True(t, strings.HasPrefix(frame, osc7577Prefix))
	require.True(t, strings.HasSuffix(frame, oscST))

	payload := strings.TrimSuffix(strings.TrimPrefix(frame, osc7577Prefix), oscST)
	body, gotMAC, ok := strings.Cut(payload, ":mac=")
	require.True(t, ok, "missing :mac= suffix in %q", payload)

	sum := sha256.Sum256([]byte(body + ":" + authValue))
	assert.Equal(t, hex.EncodeToString(sum[:]), gotMAC)

	fields := make(map[string]string)

	for part := range strings.SplitSeq(body, ":") {
		key, val, hasEq := strings.Cut(part, "=")
		require.True(t, hasEq, "invalid field %q", part)

		fields[key] = val
	}

	return fields
}

func decodeArgvField(t *testing.T, encoded string) []string {
	t.Helper()

	raw := decodeBase64Field(t, encoded)

	var argv []string

	require.NoError(t, json.Unmarshal([]byte(raw), &argv))

	return argv
}

func decodeBase64Field(t *testing.T, encoded string) string {
	t.Helper()

	decoded, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)

	return string(decoded)
}

type recordingWriter struct {
	mu     sync.Mutex
	writes []string
}

func (rw *recordingWriter) Write(data []byte) (int, error) {
	rw.mu.Lock()
	defer rw.mu.Unlock()

	rw.writes = append(rw.writes, string(data))

	return len(data), nil
}

func (rw *recordingWriter) snapshot() []string {
	rw.mu.Lock()
	defer rw.mu.Unlock()

	return slices.Clone(rw.writes)
}

type failingWriter struct {
	calls atomic.Int32
}

func (fw *failingWriter) Write(_ []byte) (int, error) {
	fw.calls.Add(1)

	return 0, errors.New("write failed")
}
