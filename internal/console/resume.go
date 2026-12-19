package console

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	osc7577Prefix = "\x1b]7577;"
	osc7577EnvVar = "OSC7577_TOKEN"
)

type resumeEnv struct {
	token string
	pid   int
	cwd   func() (string, error)
	now   func() time.Time
}

// RegisterResume emits an OSC 7577 (Program Resume Protocol) registration
// report for argv when OSC7577_TOKEN is set and returns an idempotent cleanup
// function that emits an authenticated clear=1 report with a fresh timestamp.
// A nil Status, empty argv, absent or empty OSC7577_TOKEN, or unavailable
// working directory produces no output and returns a safe no-op cleanup.
func (st *Status) RegisterResume(argv []string) func() {
	return st.registerResume(argv, resumeEnv{
		token: os.Getenv(osc7577EnvVar),
		pid:   os.Getpid(),
		cwd:   os.Getwd,
		now:   time.Now,
	})
}

func (st *Status) registerResume(argv []string, env resumeEnv) func() {
	if st == nil || env.token == "" || len(argv) == 0 || argv[0] == "" {
		return noopResumeClear
	}

	cwd, err := env.cwd()
	if err != nil || cwd == "" {
		return noopResumeClear
	}

	encodedArgv, err := encodeResumeArgv(argv)
	if err != nil {
		return noopResumeClear
	}

	encodedCwd := base64.StdEncoding.EncodeToString([]byte(cwd))
	body := buildRegisterBody(env.pid, env.now().Unix(), encodedArgv, encodedCwd)

	st.writeRaw(formatOSC7577(body, env.token))

	var clearOnce sync.Once

	return func() {
		clearOnce.Do(func() {
			clearBody := buildClearBody(env.pid, env.now().Unix())
			st.writeRaw(formatOSC7577(clearBody, env.token))
		})
	}
}

func (st *Status) writeRaw(payload []byte) {
	st.mu.Lock()
	defer st.mu.Unlock()

	_, _ = st.writer.Write(payload)
}

func noopResumeClear() {}

func encodeResumeArgv(argv []string) (string, error) {
	var buf bytes.Buffer

	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)

	if err := enc.Encode(argv); err != nil {
		return "", err
	}

	// json.Encoder.Encode appends a trailing newline; strip it before base64.
	raw := bytes.TrimSuffix(buf.Bytes(), []byte{'\n'})

	return base64.StdEncoding.EncodeToString(raw), nil
}

func buildRegisterBody(pid int, timestamp int64, encodedArgv, encodedCwd string) string {
	var buf strings.Builder

	buf.WriteString("pid=")
	buf.WriteString(strconv.Itoa(pid))
	buf.WriteString(":ts=")
	buf.WriteString(strconv.FormatInt(timestamp, 10))
	buf.WriteString(":argv=")
	buf.WriteString(encodedArgv)
	buf.WriteString(":cwd=")
	buf.WriteString(encodedCwd)

	return buf.String()
}

func buildClearBody(pid int, timestamp int64) string {
	var buf strings.Builder

	buf.WriteString("clear=1:pid=")
	buf.WriteString(strconv.Itoa(pid))
	buf.WriteString(":ts=")
	buf.WriteString(strconv.FormatInt(timestamp, 10))

	return buf.String()
}

func formatOSC7577(body, token string) []byte {
	mac := computeOSC7577MAC(body, token)

	var buf bytes.Buffer

	buf.Grow(len(osc7577Prefix) + len(body) + len(":mac=") + len(mac) + len(oscST))
	buf.WriteString(osc7577Prefix)
	buf.WriteString(body)
	buf.WriteString(":mac=")
	buf.WriteString(mac)
	buf.WriteString(oscST)

	return buf.Bytes()
}

func computeOSC7577MAC(body, token string) string {
	hasher := sha256.New()
	_, _ = hasher.Write([]byte(body))
	_, _ = hasher.Write([]byte{':'})
	_, _ = hasher.Write([]byte(token))

	return hex.EncodeToString(hasher.Sum(nil))
}
