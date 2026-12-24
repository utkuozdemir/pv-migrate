package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/utkuozdemir/pv-migrate/internal/console"
)

const (
	osc7577EnvKey  = "OSC7577_TOKEN"
	testResumeAuth = "test-session-auth-value"
)

func TestStatusResumeArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		opts statusOptions
		want []string
	}{
		{
			name: "direct binary with omitted options",
			opts: statusOptions{execName: "pv-migrate", operationID: "op-1"},
			want: []string{"pv-migrate", "status", "op-1", "-f"},
		},
		{
			name: "kubectl plugin executable with cluster and namespace options",
			opts: statusOptions{
				execName:    "/usr/local/bin/kubectl-pv_migrate",
				operationID: "fuzzy-panda",
				kubeconfig:  "/tmp/my configs/kube config",
				kubeContext: "prod-eu",
				namespace:   "payments",
			},
			want: []string{
				"/usr/local/bin/kubectl-pv_migrate", "status", "fuzzy-panda", "-f",
				"--kubeconfig", "/tmp/my configs/kube config", "--context", "prod-eu", "--namespace", "payments",
			},
		},
		{
			name: "explicit kubeconfig only",
			opts: statusOptions{execName: "pv-migrate", operationID: "op-2", kubeconfig: "/etc/kube/config"},
			want: []string{"pv-migrate", "status", "op-2", "-f", "--kubeconfig", "/etc/kube/config"},
		},
		{
			name: "explicit context and namespace only",
			opts: statusOptions{
				execName: "kubectl-pv_migrate", operationID: "op-3", kubeContext: "staging", namespace: "data",
			},
			want: []string{"kubectl-pv_migrate", "status", "op-3", "-f", "--context", "staging", "--namespace", "data"},
		},
		{name: "empty executable returns nil", opts: statusOptions{operationID: "op-4"}},
		{name: "empty operation ID returns nil", opts: statusOptions{execName: "pv-migrate"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tc.want, statusResumeArgs(tc.opts))
		})
	}
}

func TestExecuteStatusWithClient_FollowSuccessRegistersAndClearsOnce(t *testing.T) {
	t.Setenv(osc7577EnvKey, testResumeAuth)

	cli := fake.NewClientset(syntheticJob("op-ok", "app-ns", batchv1.JobStatus{Active: 1}))

	var (
		statusBuf syncBuffer
		logBuf    bytes.Buffer
	)

	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	ctx := console.WithStatus(t.Context(), console.NewStatus(&statusBuf))
	opts := statusOptions{
		execName:    "/usr/local/bin/kubectl-pv_migrate",
		kubeconfig:  "/tmp/my configs/kubeconfig",
		kubeContext: "prod",
		namespace:   "app-ns",
		operationID: "op-ok",
		follow:      true,
	}

	err := executeStatusWithClient(ctx, cli, "default", opts, logger,
		func(ctx context.Context, cli kubernetes.Interface, job *batchv1.Job, _ bool, _ *slog.Logger) error {
			inFlight := parseOSC7577Frames(t, statusBuf.String())
			require.Len(t, inFlight, 1, "registration must be emitted before waiting completes")
			assert.NotContains(t, inFlight[0], "clear")

			updated := job.DeepCopy()
			updated.Status = batchv1.JobStatus{Succeeded: 1}

			_, updateErr := cli.BatchV1().Jobs(job.Namespace).UpdateStatus(ctx, updated, metav1.UpdateOptions{})
			require.NoError(t, updateErr)

			return nil
		},
	)
	require.NoError(t, err)

	output := statusBuf.String()
	assert.NotContains(t, output, testResumeAuth)

	frames := parseOSC7577Frames(t, output)
	require.Len(t, frames, 2)
	assert.Equal(t, statusResumeArgs(opts), decodeArgv(t, frames[0]["argv"]))
	assert.Equal(t, "1", frames[1]["clear"])
	assert.Contains(t, logBuf.String(), "Job succeeded")
}

func TestExecuteStatusWithClient_FollowFailureRegistersAndClearsOnce(t *testing.T) {
	t.Setenv(osc7577EnvKey, testResumeAuth)

	cli := fake.NewClientset(syntheticJob("op-fail", "default", batchv1.JobStatus{Active: 1}))

	var statusBuf syncBuffer

	ctx := console.WithStatus(t.Context(), console.NewStatus(&statusBuf))
	opts := statusOptions{
		execName:    "pv-migrate",
		operationID: "op-fail",
		follow:      true,
	}
	wantErr := errors.New("failed to follow progress: pod exited with code 1")

	err := executeStatusWithClient(ctx, cli, "default", opts, slog.New(slog.DiscardHandler),
		func(_ context.Context, _ kubernetes.Interface, _ *batchv1.Job, _ bool, _ *slog.Logger) error {
			return wantErr
		},
	)
	require.ErrorIs(t, err, wantErr)

	output := statusBuf.String()
	assert.NotContains(t, output, testResumeAuth)

	frames := parseOSC7577Frames(t, output)
	require.Len(t, frames, 2)
	assert.NotContains(t, frames[0], "clear")
	assert.Equal(t, "1", frames[1]["clear"])
}

func TestExecuteStatusWithClient_FollowCancellationClearsPromptlyOnce(t *testing.T) {
	t.Setenv(osc7577EnvKey, testResumeAuth)

	cli := fake.NewClientset(syntheticJob("op-cancel", "default", batchv1.JobStatus{Active: 1}))

	var statusBuf syncBuffer

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	ctx = console.WithStatus(ctx, console.NewStatus(&statusBuf))
	opts := statusOptions{
		execName:    "pv-migrate",
		operationID: "op-cancel",
		follow:      true,
	}

	err := executeStatusWithClient(ctx, cli, "default", opts, slog.New(slog.DiscardHandler),
		func(ctx context.Context, _ kubernetes.Interface, _ *batchv1.Job, _ bool, _ *slog.Logger) error {
			require.Len(t, parseOSC7577Frames(t, statusBuf.String()), 1)

			cancel()

			require.Eventually(t, func() bool {
				return strings.Contains(statusBuf.String(), "clear=1")
			}, 2*time.Second, 5*time.Millisecond, "cancellation must clear registration promptly")

			inFlight := parseOSC7577Frames(t, statusBuf.String())
			require.Len(t, inFlight, 2)
			assert.Equal(t, "1", inFlight[1]["clear"])

			return ctx.Err()
		},
	)
	require.ErrorIs(t, err, context.Canceled)

	output := statusBuf.String()
	assert.NotContains(t, output, testResumeAuth)

	frames := parseOSC7577Frames(t, output)
	require.Len(t, frames, 2, "deferred cleanup must not emit a duplicate clear")
	assert.Equal(t, "1", frames[1]["clear"])
}

func TestExecuteStatusWithClient_FollowOverlappingCancelAndCleanupClearsOnce(t *testing.T) {
	t.Setenv(osc7577EnvKey, testResumeAuth)

	for range 25 {
		cli := fake.NewClientset(syntheticJob("op-race", "default", batchv1.JobStatus{Active: 1}))

		var (
			statusBuf syncBuffer
			wg        sync.WaitGroup
		)

		ctx, cancel := context.WithCancel(t.Context())
		ctx = console.WithStatus(ctx, console.NewStatus(&statusBuf))
		opts := statusOptions{
			execName:    "pv-migrate",
			operationID: "op-race",
			follow:      true,
		}

		err := executeStatusWithClient(ctx, cli, "default", opts, slog.New(slog.DiscardHandler),
			func(_ context.Context, _ kubernetes.Interface, _ *batchv1.Job, _ bool, _ *slog.Logger) error {
				ready := make(chan struct{})

				wg.Go(func() {
					close(ready)
					cancel()
				})

				<-ready

				return nil
			},
		)

		wg.Wait()
		cancel()

		require.NoError(t, err)

		output := statusBuf.String()
		assert.NotContains(t, output, testResumeAuth)

		frames := parseOSC7577Frames(t, output)
		require.Len(t, frames, 2)
		assert.NotContains(t, frames[0], "clear")
		assert.Equal(t, "1", frames[1]["clear"])
	}
}

func TestExecuteStatusWithClient_FollowWriterFailureDoesNotAlterResult(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		t.Setenv(osc7577EnvKey, testResumeAuth)

		cli := fake.NewClientset(syntheticJob("op-werr", "default", batchv1.JobStatus{Active: 1}))
		ctx := console.WithStatus(t.Context(), console.NewStatus(failingStatusWriter{}))
		opts := statusOptions{execName: "pv-migrate", operationID: "op-werr", follow: true}

		err := executeStatusWithClient(ctx, cli, "default", opts, slog.New(slog.DiscardHandler),
			func(_ context.Context, _ kubernetes.Interface, _ *batchv1.Job, _ bool, _ *slog.Logger) error {
				return nil
			},
		)
		require.NoError(t, err)
	})

	t.Run("failure", func(t *testing.T) {
		t.Setenv(osc7577EnvKey, testResumeAuth)

		cli := fake.NewClientset(syntheticJob("op-werr", "default", batchv1.JobStatus{Active: 1}))
		ctx := console.WithStatus(t.Context(), console.NewStatus(failingStatusWriter{}))
		opts := statusOptions{execName: "pv-migrate", operationID: "op-werr", follow: true}
		wantErr := errors.New("follow failed")

		err := executeStatusWithClient(ctx, cli, "default", opts, slog.New(slog.DiscardHandler),
			func(_ context.Context, _ kubernetes.Interface, _ *batchv1.Job, _ bool, _ *slog.Logger) error {
				return wantErr
			},
		)
		require.ErrorIs(t, err, wantErr)
	})
}

func TestExecuteStatusWithClient_NonRunningJobsDoNotRegister(t *testing.T) {
	tests := []struct {
		name   string
		status batchv1.JobStatus
	}{
		{name: "pending job", status: batchv1.JobStatus{}},
		{name: "succeeded job", status: batchv1.JobStatus{Succeeded: 1}},
		{name: "failed job", status: batchv1.JobStatus{Failed: 1}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(osc7577EnvKey, testResumeAuth)

			cli := fake.NewClientset(syntheticJob("op-done", "default", tc.status))

			var statusBuf syncBuffer

			ctx := console.WithStatus(t.Context(), console.NewStatus(&statusBuf))
			opts := statusOptions{execName: "pv-migrate", operationID: "op-done", follow: true}
			followed := false

			err := executeStatusWithClient(ctx, cli, "default", opts, slog.New(slog.DiscardHandler),
				func(_ context.Context, _ kubernetes.Interface, _ *batchv1.Job, _ bool, _ *slog.Logger) error {
					followed = true

					return nil
				},
			)
			require.NoError(t, err)
			assert.True(t, followed, "existing waiter path must still be invoked")
			assert.Empty(t, statusBuf.String())
		})
	}
}

func TestExecuteStatusWithClient_SkipRegistrationWithoutFollowOrJob(t *testing.T) {
	t.Run("non-follow status on running job", func(t *testing.T) {
		t.Setenv(osc7577EnvKey, testResumeAuth)

		cli := fake.NewClientset(syntheticJob("op-nof", "default", batchv1.JobStatus{Active: 1}))

		var statusBuf syncBuffer

		ctx := console.WithStatus(t.Context(), console.NewStatus(&statusBuf))
		opts := statusOptions{execName: "pv-migrate", operationID: "op-nof", follow: false}

		err := executeStatusWithClient(ctx, cli, "default", opts, slog.New(slog.DiscardHandler), nil)
		require.NoError(t, err)
		assert.Empty(t, statusBuf.String())
	})

	t.Run("missing job", func(t *testing.T) {
		t.Setenv(osc7577EnvKey, testResumeAuth)

		cli := fake.NewClientset()

		var statusBuf syncBuffer

		ctx := console.WithStatus(t.Context(), console.NewStatus(&statusBuf))
		opts := statusOptions{execName: "pv-migrate", operationID: "op-missing", follow: true}

		err := executeStatusWithClient(ctx, cli, "default", opts, slog.New(slog.DiscardHandler), nil)
		require.ErrorContains(t, err, "no job found for operation op-missing")
		assert.Empty(t, statusBuf.String())
	})
}

func TestExecuteStatusWithClient_SkipRegistrationWithoutTokenOrReporter(t *testing.T) {
	t.Run("absent token", func(t *testing.T) {
		t.Setenv(osc7577EnvKey, "")

		cli := fake.NewClientset(syntheticJob("op-notok", "default", batchv1.JobStatus{Active: 1}))

		var statusBuf syncBuffer

		ctx := console.WithStatus(t.Context(), console.NewStatus(&statusBuf))
		opts := statusOptions{execName: "pv-migrate", operationID: "op-notok", follow: true}
		followed := false

		err := executeStatusWithClient(ctx, cli, "default", opts, slog.New(slog.DiscardHandler),
			func(_ context.Context, _ kubernetes.Interface, _ *batchv1.Job, _ bool, _ *slog.Logger) error {
				followed = true

				return nil
			},
		)
		require.NoError(t, err)
		assert.True(t, followed)
		assert.Empty(t, statusBuf.String())
	})

	t.Run("nil status reporter", func(t *testing.T) {
		t.Setenv(osc7577EnvKey, testResumeAuth)

		cli := fake.NewClientset(syntheticJob("op-nil", "default", batchv1.JobStatus{Active: 1}))
		opts := statusOptions{execName: "pv-migrate", operationID: "op-nil", follow: true}
		followed := false

		err := executeStatusWithClient(t.Context(), cli, "default", opts, slog.New(slog.DiscardHandler),
			func(_ context.Context, _ kubernetes.Interface, _ *batchv1.Job, _ bool, _ *slog.Logger) error {
				followed = true

				return nil
			},
		)
		require.NoError(t, err)
		assert.True(t, followed)
	})
}

func syntheticJob(operationID, namespace string, status batchv1.JobStatus) *batchv1.Job {
	return &batchv1.Job{
		Name:      "pv-migrate-" + operationID + "-mount-rsync",
		Namespace: namespace,
		Labels: map[string]string{
			"app.kubernetes.io/managed-by": "Helm",
		},
		Status: status,
	}
}

func parseOSC7577Frames(t *testing.T, output string) []map[string]string {
	t.Helper()

	const (
		prefix = "\x1b]7577;"
		st     = "\x1b\\"
	)

	var frames []map[string]string

	remaining := output

	for {
		_, afterPrefix, found := strings.Cut(remaining, prefix)
		if !found {
			break
		}

		payload, rest, hasST := strings.Cut(afterPrefix, st)
		require.True(t, hasST, "unterminated OSC 7577 frame in %q", afterPrefix)

		body, gotMAC, hasMAC := strings.Cut(payload, ":mac=")
		require.True(t, hasMAC, "missing :mac= in %q", payload)

		sum := sha256.Sum256([]byte(body + ":" + testResumeAuth))
		assert.Equal(t, hex.EncodeToString(sum[:]), gotMAC)

		fields := make(map[string]string)

		for part := range strings.SplitSeq(body, ":") {
			key, val, hasEq := strings.Cut(part, "=")
			require.True(t, hasEq, "invalid field %q", part)

			fields[key] = val
		}

		frames = append(frames, fields)
		remaining = rest
	}

	return frames
}

func decodeArgv(t *testing.T, encoded string) []string {
	t.Helper()

	decoded, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)

	var argv []string

	require.NoError(t, json.Unmarshal(decoded, &argv))

	return argv
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (sb *syncBuffer) Write(data []byte) (int, error) {
	sb.mu.Lock()
	defer sb.mu.Unlock()

	return sb.buf.Write(data)
}

func (sb *syncBuffer) String() string {
	sb.mu.Lock()
	defer sb.mu.Unlock()

	return sb.buf.String()
}

type failingStatusWriter struct{}

func (failingStatusWriter) Write(_ []byte) (int, error) {
	return 0, errors.New("terminal write failed")
}
