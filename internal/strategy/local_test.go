package strategy

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/neilotoole/slogt/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gossh "golang.org/x/crypto/ssh"
	v1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"

	"github.com/utkuozdemir/pv-migrate/internal/k8s"
	"github.com/utkuozdemir/pv-migrate/internal/migration"
	"github.com/utkuozdemir/pv-migrate/internal/progresslog"
	"github.com/utkuozdemir/pv-migrate/internal/pvc"
	"github.com/utkuozdemir/pv-migrate/internal/rsync"
	rsyncprogress "github.com/utkuozdemir/pv-migrate/internal/rsync/progress"
	"github.com/utkuozdemir/pv-migrate/internal/ssh"
)

// stubExitError stands in for the SSH exit error, whose status cannot be set from
// outside its own package.
type stubExitError struct {
	status int
}

func (e *stubExitError) Error() string {
	return fmt.Sprintf("Process exited with status %d", e.status)
}

func (e *stubExitError) ExitStatus() int {
	return e.status
}

// TestCompleteRsyncSessionOnVanishedFiles guards against a hang rather than a
// wrong value. The progress logger retries its stream until it is told the
// transfer finished, so treating exit 24 as a success by returning early would
// leave it running and the group it belongs to would never finish.
func TestCompleteRsyncSessionOnVanishedFiles(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	logger := slogt.New(t)

	reader, writer := io.Pipe()

	progressLogger := progresslog.NewLogger(progresslog.LoggerOptions{
		Writer:        io.Discard,
		LogStreamFunc: func(context.Context) (io.ReadCloser, error) { return reader, nil },
		ParseLineFunc: rsyncprogress.ParseLine,
	})

	done := make(chan error, 1)

	go func() { done <- progressLogger.Start(ctx, logger) }()

	// The session ended, so its output stream ends with it.
	require.NoError(t, writer.Close())

	var vanished bool

	require.NoError(t, completeRsyncSession(ctx, &stubExitError{status: 24}, progressLogger, &vanished))
	assert.True(t, vanished)

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the progress logger never finished, so a vanished-files exit would deadlock the migration")
	}
}

// TestCompleteRsyncSessionOnFailure pins that a real failure comes back marked
// as the session's own, so the caller explains it with the exit status and the
// output tail once the progress goroutines have stopped.
func TestCompleteRsyncSessionOnFailure(t *testing.T) {
	t.Parallel()

	progressLogger := progresslog.NewLogger(progresslog.LoggerOptions{Writer: io.Discard})

	var vanished bool

	err := completeRsyncSession(t.Context(), &stubExitError{status: 23}, progressLogger, &vanished)
	require.Error(t, err)
	assert.False(t, vanished)

	var sessionErr *rsyncRunError

	require.ErrorAs(t, err, &sessionErr)
	assert.Contains(t, sessionErr.Error(), "Process exited with status 23")

	enriched := rsyncSessionError(sessionErr.err, []string{"some raw line"})
	assert.Contains(t, enriched.Error(), `(partial transfer due to error)`)
}

// TestLineTailCapturesAtTheSource pins the property the tail exists for: it has
// seen everything the moment a write returns, including a final line without a
// newline, so a failure message built right after the session ends is complete.
func TestLineTailCapturesAtTheSource(t *testing.T) {
	t.Parallel()

	tail := &lineTail{limit: 3}

	_, err := tail.Write([]byte("one\ntwo\rthree\nfour\nrsync error: some fatal thing (code 12)"))
	require.NoError(t, err)

	assert.Equal(t,
		[]string{"two", "three", "four", "rsync error: some fatal thing (code 12)"},
		tail.Lines())
}

func TestRsyncSessionErrorKeepsTheRawOutput(t *testing.T) {
	t.Parallel()

	err := rsyncSessionError(&stubExitError{status: 12}, []string{"rsync: connection unexpectedly closed", "tail"})
	require.Error(t, err)

	assert.Contains(t, err.Error(), `(error in rsync protocol data stream)`)
	assert.Contains(t, err.Error(), "last lines of rsync output:\nrsync: connection unexpectedly closed\ntail")
}

// TestRsyncSessionErrorWithoutAnExitStatus covers the failures that never ran
// rsync at all, where there is no code to interpret.
func TestRsyncSessionErrorWithoutAnExitStatus(t *testing.T) {
	t.Parallel()

	err := rsyncSessionError(io.ErrUnexpectedEOF, nil)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	assert.NotContains(t, err.Error(), "rsync documents")
}

func TestBuildLocalValuesPinsHostKey(t *testing.T) {
	t.Parallel()

	keys, err := prepareLocalKeys("mldsa44-ed25519", slog.New(slog.DiscardHandler))
	require.NoError(t, err)

	cli := &k8s.ClusterClient{RestConfig: &rest.Config{Host: "https://127.0.0.1:6443"}, KubeClient: fake.NewClientset()}
	mig := &migration.Migration{
		Request: &migration.Request{KeyAlgorithm: "mldsa44-ed25519", Writer: io.Discard},
		SourceInfo: &pvc.Info{
			ClusterClient: cli,
			Claim:         &v1.PersistentVolumeClaim{Namespace: "src-ns", Name: "src"},
		},
		DestInfo: &pvc.Info{
			ClusterClient: cli,
			Claim:         &v1.PersistentVolumeClaim{Namespace: "dst-ns", Name: "dst"},
		},
	}

	srcVals := buildLocalSourceValues(mig, keys)
	dstVals := buildLocalDestValues(mig, keys)

	srcSSHD, ok := srcVals[sshdComponent].(map[string]any)
	require.True(t, ok)
	dstSSHD, ok := dstVals[sshdComponent].(map[string]any)
	require.True(t, ok)

	assert.Equal(t, "/tmp/id_mldsa44_ed25519", srcSSHD["privateKeyMountPath"])
	assert.Equal(t, keys.userPriv, srcSSHD["privateKey"])
	assert.NotEqual(t, keys.userPriv, dstSSHD["hostKey"], "host key must be distinct from user key")
	assert.Equal(t, dstSSHD["hostKey"], srcSSHD["hostKey"])

	hostPriv, ok := dstSSHD["hostKey"].(string)
	require.True(t, ok)

	hostSigner, err := gossh.ParsePrivateKey([]byte(hostPriv))
	require.NoError(t, err)

	wantKnownHosts := ssh.FormatKnownHostsEntry(
		rsync.HostKeyAlias,
		string(gossh.MarshalAuthorizedKey(hostSigner.PublicKey())),
	)
	assert.Equal(t, wantKnownHosts, srcSSHD["knownHosts"])
	assert.Empty(t, dstSSHD["knownHosts"])
	assert.Empty(t, dstSSHD["privateKey"])
	assert.Contains(t, keys.hostAlgos, gossh.KeyAlgoMLDSA44Ed25519)
}
