package console

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	osc7501Prefix = "\x1b]7501;"
	osc94Prefix   = "\x1b]9;4;"
	oscST         = "\x1b\\"
	statusApp     = "pv-migrate"

	maxMsgBytes = 200
)

type statusContextKey struct{}

// StatusEnabled reports whether terminal status and progress escape sequences
// should be emitted. NO_COLOR is deliberately not checked because it disables
// ANSI colors rather than terminal status or progress reporting.
func StatusEnabled(isTerminal, structuredLogs bool) bool {
	return isTerminal && !structuredLogs && os.Getenv("TERM") != "dumb"
}

// WithStatus returns a copy of ctx carrying status.
func WithStatus(ctx context.Context, status *Status) context.Context {
	return context.WithValue(ctx, statusContextKey{}, status)
}

// StatusFromContext returns the Status attached to ctx, or nil if none is set.
func StatusFromContext(ctx context.Context) *Status {
	if ctx == nil {
		return nil
	}

	status, _ := ctx.Value(statusContextKey{}).(*Status)

	return status
}

// Status emits OSC 7501 (Program Status Protocol) and OSC 9;4 (tab/taskbar
// progress) sequences to an interactive terminal. A nil *Status is a safe
// no-op on every method.
type Status struct {
	mu          sync.Mutex
	writer      io.Writer
	msg         string
	lastPercent int
}

// NewStatus returns a Status writing to writer, or nil if writer is nil.
func NewStatus(writer io.Writer) *Status {
	if writer == nil {
		return nil
	}

	return &Status{
		writer:      writer,
		lastPercent: -1,
	}
}

// Working sets the terminal status to indeterminate working with msg.
func (st *Status) Working(msg string) {
	if st == nil {
		return
	}

	st.mu.Lock()
	defer st.mu.Unlock()

	st.msg = sanitizeStatusMsg(msg)
	st.lastPercent = -1

	st.emit("working", -1, st.msg, "3")
}

// Progress updates the active working status with a percentage from 0 to 100.
func (st *Status) Progress(percent int) {
	if st == nil {
		return
	}

	percent = min(max(percent, 0), 100)

	st.mu.Lock()
	defer st.mu.Unlock()

	if percent == st.lastPercent {
		return
	}

	st.lastPercent = percent

	st.emit("working", percent, st.msg, "1;"+strconv.Itoa(percent))
}

// Idle marks the program idle and clears OSC 9;4 progress.
func (st *Status) Idle() {
	if st == nil {
		return
	}

	st.mu.Lock()
	defer st.mu.Unlock()

	st.lastPercent = -1

	st.emit("idle", -1, "", "0")
}

// Finish reports the terminal outcome from ctx and err: idle when cancelled,
// error when err is non-nil, and done with doneMsg otherwise.
func (st *Status) Finish(ctx context.Context, err error, doneMsg string) {
	if st == nil {
		return
	}

	switch {
	case ctx != nil && ctx.Err() != nil:
		st.Idle()
	case err != nil:
		st.fail(err.Error())
	default:
		st.done(doneMsg)
	}
}

func (st *Status) done(msg string) {
	st.mu.Lock()
	defer st.mu.Unlock()

	st.lastPercent = -1

	st.emit("done", -1, sanitizeStatusMsg(msg), "0")
}

func (st *Status) fail(msg string) {
	st.mu.Lock()
	defer st.mu.Unlock()

	st.lastPercent = -1

	// Clear OSC 9;4 (0) instead of leaving an error bar (2): OSC 9;4 has no
	// standard dismiss-on-focus lifecycle across terminals, so an error bar left
	// on exit stays stuck in terminals without shell integration, whereas OSC 7501
	// persists state=error until the user focuses the tab.
	st.emit("error", -1, sanitizeStatusMsg(msg), "0")
}

func (st *Status) emit(state string, progress int, msg, osc94Params string) {
	var buf bytes.Buffer

	// Emit OSC 7501 before OSC 9;4 in the same write. Per the OSC 7501 spec,
	// supporting terminals stop mapping OSC 9;4 once they see an OSC 7501 report,
	// so sending OSC 7501 first avoids a transient OSC 9;4 overwrite.
	buf.WriteString(osc7501Prefix)
	buf.WriteString("state=")
	buf.WriteString(state)
	buf.WriteString(":app=")
	buf.WriteString(statusApp)

	if progress >= 0 {
		buf.WriteString(":progress=")
		buf.WriteString(strconv.Itoa(progress))
	}

	if msg != "" {
		buf.WriteString(":msg=")
		buf.WriteString(base64.StdEncoding.EncodeToString([]byte(msg)))
	}

	buf.WriteString(oscST)

	buf.WriteString(osc94Prefix)
	buf.WriteString(osc94Params)
	buf.WriteString(oscST)

	_, _ = st.writer.Write(buf.Bytes())
}

func sanitizeStatusMsg(raw string) string {
	if raw == "" {
		return ""
	}

	for line := range strings.FieldsFuncSeq(raw, func(rn rune) bool {
		return rn == '\n' || rn == '\r'
	}) {
		cleaned := cleanSingleLine(line)
		if cleaned != "" {
			return truncateUTF8(cleaned)
		}
	}

	return ""
}

func cleanSingleLine(line string) string {
	valid := strings.ToValidUTF8(line, "")

	var out strings.Builder

	out.Grow(len(valid))

	prevSpace := false

	for _, rn := range valid {
		switch {
		case rn == '\t' || rn == ' ':
			if out.Len() > 0 && !prevSpace {
				out.WriteByte(' ')

				prevSpace = true
			}
		case isControlRune(rn):
			continue
		default:
			out.WriteRune(rn)

			prevSpace = false
		}
	}

	return strings.TrimRight(out.String(), " ")
}

func isControlRune(rn rune) bool {
	return (rn >= 0x00 && rn <= 0x1F) || rn == 0x7F || (rn >= 0x80 && rn <= 0x9F)
}

func truncateUTF8(text string) string {
	const ellipsis = "..."

	if len(text) <= maxMsgBytes {
		return text
	}

	cut := maxMsgBytes - len(ellipsis)
	for !utf8.RuneStart(text[cut]) {
		cut--
	}

	return text[:cut] + ellipsis
}
