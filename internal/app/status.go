package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/utkuozdemir/pv-migrate/internal/console"
	"github.com/utkuozdemir/pv-migrate/internal/jobprogress"
	"github.com/utkuozdemir/pv-migrate/internal/k8s"
	"github.com/utkuozdemir/pv-migrate/internal/narrate"
	"github.com/utkuozdemir/pv-migrate/internal/progresslog"
)

func buildStatusCmd(logger **slog.Logger) *cobra.Command {
	var (
		kubeconfig  string
		kubeContext string
		namespace   string
		follow      bool
	)

	cmd := &cobra.Command{
		Use:   "status <operation-id>",
		Short: "Show the status of a detached operation",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if args[0] == "" {
				return errors.New("operation ID must not be empty")
			}

			return runStatus(cmd.Context(), *logger, kubeconfig, kubeContext, namespace, args[0], follow,
				structuredLogsRequested(cmd))
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&kubeconfig, "kubeconfig", "", "Path to the kubeconfig file")
	flags.StringVar(&kubeContext, "context", "", "Kubernetes context to use")
	flags.StringVarP(&namespace, "namespace", "n", "", "Namespace to search (default: all namespaces)")
	flags.BoolVarP(&follow, "follow", "f", false, "Follow operation progress")

	return cmd
}

type statusOptions struct {
	execName       string
	kubeconfig     string
	kubeContext    string
	namespace      string
	operationID    string
	follow         bool
	structuredLogs bool
}

type jobFollowerFunc func(
	ctx context.Context, cli kubernetes.Interface, job *batchv1.Job, structuredLogs bool, logger *slog.Logger,
) error

func runStatus(
	ctx context.Context, logger *slog.Logger, kubeconfig, kubeContext, namespace, operationID string,
	follow, structuredLogs bool,
) error {
	opts := statusOptions{
		execName:       currentExecName(),
		kubeconfig:     kubeconfig,
		kubeContext:    kubeContext,
		namespace:      namespace,
		operationID:    operationID,
		follow:         follow,
		structuredLogs: structuredLogs,
	}

	if follow {
		return runWithTerminalStatus(
			ctx, os.Stderr, structuredLogs,
			"Following "+operationID, "Operation "+operationID+" succeeded",
			func(ctx context.Context) error {
				return executeStatus(ctx, logger, opts)
			},
		)
	}

	return executeStatus(ctx, logger, opts)
}

func executeStatus(ctx context.Context, logger *slog.Logger, opts statusOptions) error {
	client, err := k8s.GetClusterClient(opts.kubeconfig, opts.kubeContext, logger)
	if err != nil {
		return err
	}

	return executeStatusWithClient(ctx, client.KubeClient, client.NsInContext, opts, logger, followJobProgress)
}

func executeStatusWithClient(
	ctx context.Context,
	cli kubernetes.Interface,
	defaultNamespace string,
	opts statusOptions,
	logger *slog.Logger,
	followFn jobFollowerFunc,
) error {
	ns := opts.namespace
	if ns == "" {
		ns = defaultNamespace
	}

	job, err := k8s.FindDataMoverJob(ctx, cli, ns, opts.operationID, logger)
	if err != nil {
		return err
	}

	if opts.follow {
		return followStatusJob(ctx, cli, job, opts, logger, followFn)
	}

	if job.Status.Active > 0 {
		printJobProgress(ctx, cli, job, logger)
	}

	// A failed operation is why status gets run at all, so the one-line status
	// alone would bury the answer the pod still holds. The status line leads, so
	// the evidence below it has context, then the explanation closes, and the
	// exit code is non-zero so automation sees the failure too.
	if job.Status.Failed > 0 {
		return reportFailedJob(ctx, cli, job, opts.operationID, opts.structuredLogs, logger)
	}

	printJobStatus(job, logger)
	k8s.WarnCompletedJob(ctx, cli, job, narrate.Detail(logger, 1))

	return nil
}

func followStatusJob(
	ctx context.Context,
	cli kubernetes.Interface,
	job *batchv1.Job,
	opts statusOptions,
	logger *slog.Logger,
	followFn jobFollowerFunc,
) error {
	if status := console.StatusFromContext(ctx); status != nil && isJobRunning(job) {
		clearResume := status.RegisterResume(statusResumeArgs(opts))
		defer clearResume()

		stopClear := context.AfterFunc(ctx, clearResume)
		defer stopClear()
	}

	// No special case for an already-finished job: the waiter handles a
	// terminal pod, and it is the only path that explains the exit code.
	err := followFn(ctx, cli, job, opts.structuredLogs, logger)
	job = refreshJob(ctx, cli, job, logger)
	printJobStatus(job, logger)

	return err
}

func currentExecName() string {
	if len(os.Args) == 0 {
		return ""
	}

	return os.Args[0]
}

func isJobRunning(job *batchv1.Job) bool {
	return job != nil && job.Status.Active > 0 && job.Status.Succeeded == 0 && job.Status.Failed == 0
}

func statusResumeArgs(opts statusOptions) []string {
	if opts.execName == "" || opts.operationID == "" {
		return nil
	}

	args := []string{opts.execName, "status", opts.operationID, "-f"}

	if opts.kubeconfig != "" {
		args = append(args, "--kubeconfig", opts.kubeconfig)
	}

	if opts.kubeContext != "" {
		args = append(args, "--context", opts.kubeContext)
	}

	if opts.namespace != "" {
		args = append(args, "--namespace", opts.namespace)
	}

	return args
}

func reportFailedJob(
	ctx context.Context, cli kubernetes.Interface, job *batchv1.Job, operationID string,
	structuredLogs bool, logger *slog.Logger,
) error {
	printJobStatus(job, logger)

	palette := console.Palette{Enabled: console.ForTerminal(isatty.IsTerminal(os.Stderr.Fd()), structuredLogs)}
	explanation := k8s.DescribeJobFailure(ctx, cli, job)

	// The migration summary's shape: the verdict with its cause first, the
	// evidence below it. In structured mode the explanation travels as a
	// record instead, and the evidence follows the same rule.
	if structuredLogs {
		if explanation != "" {
			logger.Error("❌ Operation failed", "error", explanation)
		}
	} else {
		fmt.Fprintf(os.Stderr, "\n%s\n", palette.Bold("Why the operation failed:"))

		for line := range strings.SplitSeq(explanation, "\n") {
			fmt.Fprintf(os.Stderr, "  %s\n", palette.Quote(line))
		}
	}

	k8s.WriteJobFailureEvidence(ctx, cli, job, structuredLogs, palette, os.Stderr, logger)

	return fmt.Errorf("operation %s failed", operationID)
}

func followJobProgress(
	ctx context.Context, cli kubernetes.Interface, job *batchv1.Job, structuredLogs bool, logger *slog.Logger,
) error {
	logger.Info("👀 Following job", "job", job.Name, "mover", jobprogress.Description(job.Name))

	palette := console.Palette{Enabled: console.ForTerminal(isatty.IsTerminal(os.Stderr.Fd()), structuredLogs)}

	if err := k8s.WaitForJobCompletion(ctx, cli, job.Namespace, job.Name,
		isatty.IsTerminal(os.Stderr.Fd()), structuredLogs,
		palette, os.Stderr, narrate.Detail(logger, 1)); err != nil {
		return fmt.Errorf("failed to follow progress: %w", err)
	}

	return nil
}

func refreshJob(ctx context.Context, cli kubernetes.Interface, job *batchv1.Job, logger *slog.Logger) *batchv1.Job {
	refreshed, err := cli.BatchV1().Jobs(job.Namespace).Get(ctx, job.Name, metav1.GetOptions{})
	if err != nil {
		logger.Debug("Failed to refresh the job status", "job", job.Namespace+"/"+job.Name, "error", err)

		return job
	}

	return refreshed
}

func printJobProgress(ctx context.Context, cli kubernetes.Interface, job *batchv1.Job, logger *slog.Logger) {
	pod, err := k8s.FindJobPod(ctx, cli, job)
	if err != nil {
		return
	}

	tailLines := int64(5) //nolint:mnd

	stream, err := cli.CoreV1().Pods(job.Namespace).GetLogs(pod.Name,
		&corev1.PodLogOptions{TailLines: &tailLines}).Stream(ctx)
	if err != nil {
		return
	}

	defer stream.Close()

	data, err := io.ReadAll(stream)
	if err != nil {
		return
	}

	latest, ok := jobprogress.FindLast(job.Name, string(data))
	if !ok {
		return
	}

	narrate.Detail(logger, 1).Info("📊 Progress", "percent", latest.Percentage,
		"transferred", progresslog.FormatBytes(latest.Transferred), "total", progresslog.FormatBytes(latest.Total))
}

func printJobStatus(job *batchv1.Job, logger *slog.Logger) {
	var status string

	switch {
	case job.Status.Succeeded > 0:
		status = "Succeeded"
	case job.Status.Failed > 0:
		status = "Failed"
	case job.Status.Active > 0:
		status = "Running"
	default:
		status = "Pending"
	}

	elapsed := jobElapsed(job)

	// The level carries the state: a failed operation announced at a green INFO
	// reads as fine on a skim.
	logFn := logger.Info

	switch {
	case job.Status.Failed > 0:
		logFn = logger.Error
	case job.Status.Succeeded == 0 && job.Status.Active == 0:
		logFn = logger.Warn
	}

	message := map[string]string{
		"Succeeded": "✅ Job succeeded",
		"Failed":    "❌ Job failed",
		"Running":   "🏃 Job is running",
		"Pending":   "⏳ Job is pending",
	}[status]

	args := []any{"job", job.Name, "namespace", job.Namespace}
	if elapsed != "" {
		args = append(args, "duration", elapsed)
	}

	logFn(message, args...)
}

// jobElapsed reports how long the job ran. A failed job has no completion
// time, and "now minus start" on one that failed days ago reads as a days-long
// run, so the failure condition's transition time is the end when it is there.
func jobElapsed(job *batchv1.Job) string {
	if job.Status.StartTime == nil {
		return ""
	}

	end := time.Now()

	switch {
	case job.Status.CompletionTime != nil:
		end = job.Status.CompletionTime.Time
	case job.Status.Failed > 0:
		for i := range job.Status.Conditions {
			cond := &job.Status.Conditions[i]
			if cond.Type == batchv1.JobFailed && cond.Status == corev1.ConditionTrue &&
				!cond.LastTransitionTime.IsZero() {
				end = cond.LastTransitionTime.Time

				break
			}
		}
	}

	return end.Sub(job.Status.StartTime.Time).Truncate(time.Second).String()
}
