package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/lmittmann/tint"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
	"k8s.io/klog/v2"

	"github.com/utkuozdemir/pv-migrate/internal/console"
	"github.com/utkuozdemir/pv-migrate/internal/narrate"
	"github.com/utkuozdemir/pv-migrate/internal/util"
	"github.com/utkuozdemir/pv-migrate/pvmigrate"
)

// isReleaseVersion reports whether version looks like a real GoReleaser release
// (e.g. "2.3.0", "2.3.0-rc.1") as opposed to a dev or snapshot build.
func isReleaseVersion(version string) bool {
	return version != "" && !strings.Contains(version, "SNAPSHOT") && !strings.Contains(version, "dev")
}

// releaseImageTag returns the version as an image tag suitable for Docker images.
// GoReleaser sets version without the "v" prefix (e.g. "2.3.0", "2.3.0-rc.1",
// "2.2.1-SNAPSHOT-43a0f03"), while local builds default to "dev".
// Returns empty string for dev and snapshot builds.
func releaseImageTag(version string) string {
	if !isReleaseVersion(version) {
		return ""
	}

	return "v" + version
}

// releaseChartVersion returns the version for the embedded Helm chart metadata.
// Returns empty string for dev and snapshot builds, letting the chart's built-in
// version (0.0.0) remain unchanged.
func releaseChartVersion(version string) string {
	if !isReleaseVersion(version) {
		return ""
	}

	return version
}

const (
	FlagLogLevel  = "log-level"
	FlagLogFormat = "log-format"

	logFormatText = "text"
	logFormatJSON = "json"

	FlagSource           = "source"
	FlagSourceKubeconfig = "source-kubeconfig"
	FlagSourceContext    = "source-context"
	FlagSourceNamespace  = "source-namespace"
	FlagSourcePath       = "source-path"

	FlagDest                = "dest"
	FlagDestKubeconfig      = "dest-kubeconfig"
	FlagDestContext         = "dest-context"
	FlagDestNamespace       = "dest-namespace"
	FlagDestPath            = "dest-path"
	FlagDestHostOverride    = "dest-host-override"
	FlagLoadBalancerTimeout = "loadbalancer-timeout"

	FlagID = "id"

	FlagDestDeleteExtraneousFiles = "dest-delete-extraneous-files"
	FlagIgnoreMounted             = "ignore-mounted"
	FlagIgnoreSizes               = "ignore-sizes"
	FlagNoChown                   = "no-chown"
	FlagDetach                    = "detach"
	FlagNoCleanup                 = "no-cleanup"
	FlagNoCleanupOnFailure        = "no-cleanup-on-failure"
	FlagShowProgressBar           = "show-progress-bar"
	FlagSourceMountReadWrite      = "source-mount-read-write"
	FlagStrategies                = "strategies"
	FlagSSHKeyAlgorithm           = "ssh-key-algorithm"
	FlagSSHReverseTunnelPort      = "ssh-reverse-tunnel-port"
	FlagNoCompress                = "no-compress"
	FlagNonRoot                   = "non-root"
	FlagRsyncExtraArgs            = "rsync-extra-args"
	FlagRsyncPush                 = "rsync-push"

	FlagHelmTimeout   = "helm-timeout"
	FlagHelmValues    = "helm-values"
	FlagHelmSet       = "helm-set"
	FlagHelmSetString = "helm-set-string"
	FlagHelmSetFile   = "helm-set-file"
)

var completionFuncNoFileComplete = func(*cobra.Command, []string,
	string,
) ([]cobra.Completion, cobra.ShellCompDirective) {
	return nil, cobra.ShellCompDirectiveNoFileComp
}

type Options struct {
	LogLevel  string
	LogFormat string

	Migration pvmigrate.Migration

	// intermediate fields for cobra flag binding
	strategies   []string
	keyAlgorithm string
}

//nolint:funlen
func BuildMigrateCmd(ctx context.Context, version, commit, date string, logger *slog.Logger) (*cobra.Command, error) {
	versionStr := fmt.Sprintf("%s (commit: %s) (build date: %s)", version, commit, date)
	use := fmt.Sprintf(
		"%s [--%s=<source-ns>] --%s=<source-pvc> [--%s=<dest-ns>] --%s=<dest-pvc>",
		appName, FlagSourceNamespace, FlagSource, FlagDestNamespace, FlagDest,
	)

	writer := os.Stderr
	isATTY := isatty.IsTerminal(writer.Fd())

	var migration pvmigrate.Migration

	migration.ImageTag = releaseImageTag(version)
	migration.ChartVersion = releaseChartVersion(version)
	migration.ApplyDefaults()
	migration.ShowProgressBar = isATTY

	options := Options{
		LogLevel:     slog.LevelInfo.String(),
		LogFormat:    logFormatText,
		Migration:    migration,
		strategies:   util.ConvertStrings[string](migration.Strategies),
		keyAlgorithm: string(migration.KeyAlgorithm),
	}

	cmd := cobra.Command{
		Use:           use,
		Short:         "Migrate data from one Kubernetes PersistentVolumeClaim to another",
		Args:          cobra.NoArgs,
		Version:       versionStr,
		SilenceErrors: true, // we log the error with our own logger with custom format and wrapping
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true // usage should only be printed when there is a usage error (e.g., invalid flags)

			if logger != nil { // external logger provided (e.g. tests)
				return nil
			}

			var err error

			if logger, err = buildLogger(options.LogLevel, options.LogFormat, writer, isATTY); err != nil {
				return fmt.Errorf("failed to build logger: %w", err)
			}

			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error { //nolint:contextcheck
			return runMigration(cmd, &options, writer, logger)
		},
	}

	logLevels := []string{
		slog.LevelDebug.String(),
		slog.LevelInfo.String(),
		slog.LevelWarn.String(),
		slog.LevelError.String(),
	}
	logFormats := []string{
		logFormatText,
		logFormatJSON,
	}

	if err := setMigrateCmdFlags(&cmd, &options, logLevels, logFormats); err != nil {
		return nil, fmt.Errorf("failed to set flags: %w", err)
	}

	if err := setMigrateCmdCompletion(ctx, &cmd, logLevels, logFormats); err != nil {
		return nil, fmt.Errorf("failed to set completion: %w", err)
	}

	cmd.AddCommand(buildCompletionCmd())
	cmd.AddCommand(buildCleanupCmd(&logger)) //nolint:contextcheck
	cmd.AddCommand(buildStatusCmd(&logger))  //nolint:contextcheck

	backupCmd, err := buildBackupCmd(&logger, migration.ImageTag, migration.ChartVersion) //nolint:contextcheck
	if err != nil {
		return nil, fmt.Errorf("failed to build backup command: %w", err)
	}

	restoreCmd, err := buildRestoreCmd(&logger, migration.ImageTag, migration.ChartVersion) //nolint:contextcheck
	if err != nil {
		return nil, fmt.Errorf("failed to build restore command: %w", err)
	}

	cmd.AddCommand(backupCmd)
	cmd.AddCommand(restoreCmd)

	cmd.InitDefaultVersionFlag()
	versionFlag := cmd.Flags().Lookup("version")
	versionFlag.Usage = strings.ToUpper(versionFlag.Usage[:1]) + versionFlag.Usage[1:]

	return &cmd, nil
}

func setMigrateCmdCompletion(
	ctx context.Context,
	cmd *cobra.Command,
	levels, formats []string,
) error {
	completions := []struct {
		flag string
		fn   cobra.CompletionFunc
	}{
		{FlagLogLevel, buildStaticSliceCompletionFunc(levels)},
		{FlagLogFormat, buildStaticSliceCompletionFunc(formats)},
		{FlagSourceContext, buildKubeContextCompletionFunc(FlagSourceKubeconfig)},
		{FlagSourceNamespace, buildKubeNSCompletionFunc(ctx, FlagSourceKubeconfig, FlagSourceContext)},
		{FlagSourcePath, completionFuncNoFileComplete},
		{FlagDestContext, buildKubeContextCompletionFunc(FlagDestKubeconfig)},
		{FlagDestNamespace, buildKubeNSCompletionFunc(ctx, FlagDestKubeconfig, FlagDestContext)},
		{FlagDestPath, completionFuncNoFileComplete},
		{FlagStrategies, buildSliceCompletionFunc(util.ConvertStrings[string](pvmigrate.AllStrategies))},
		{FlagSSHKeyAlgorithm, buildStaticSliceCompletionFunc(util.ConvertStrings[string](pvmigrate.KeyAlgorithms))},
		{FlagID, completionFuncNoFileComplete},
		{FlagHelmSet, completionFuncNoFileComplete},
		{FlagHelmSetString, completionFuncNoFileComplete},
		{FlagHelmSetFile, completionFuncNoFileComplete},
		{FlagSource, buildPVCCompletionFunc(ctx, false)},
		{FlagDest, buildPVCCompletionFunc(ctx, true)},
	}

	for _, c := range completions {
		if err := cmd.RegisterFlagCompletionFunc(c.flag, c.fn); err != nil {
			return fmt.Errorf("failed to register completion for flag %q: %w", c.flag, err)
		}
	}

	return nil
}

//nolint:funlen
func setMigrateCmdFlags(cmd *cobra.Command, options *Options, logLevels, logFormats []string) error {
	persistentFlags := cmd.PersistentFlags()
	flags := cmd.Flags()
	migration := &options.Migration

	persistentFlags.StringVar(&options.LogLevel, FlagLogLevel, options.LogLevel,
		"Log level, one of "+strings.Join(logLevels, ", ")+
			" or an slog-parseable level: https://pkg.go.dev/log/slog#Level.UnmarshalText")
	persistentFlags.StringVar(&options.LogFormat, FlagLogFormat, options.LogFormat,
		"Log format, one of "+strings.Join(logFormats, ", "))

	flags.StringVarP(
		&migration.Source.KubeconfigPath,
		FlagSourceKubeconfig,
		"k",
		options.Migration.Source.KubeconfigPath,
		"Path of the kubeconfig file of the source PVC",
	)
	flags.StringVarP(&migration.Source.Context, FlagSourceContext, "c", migration.Source.Context,
		"Context in the kubeconfig file of the source PVC")
	flags.StringVarP(&migration.Source.Namespace, FlagSourceNamespace, "n", migration.Source.Namespace,
		"Namespace of the source PVC")
	flags.StringVar(&migration.Source.Name, FlagSource, migration.Source.Name, "Source PVC name")

	if err := cmd.MarkFlagRequired(FlagSource); err != nil {
		return fmt.Errorf("failed to mark flag %q as required: %w", FlagSource, err)
	}

	flags.StringVarP(&migration.Source.Path, FlagSourcePath, "p", migration.Source.Path,
		"Filesystem path to migrate in the source PVC")

	flags.StringVarP(&migration.Dest.KubeconfigPath, FlagDestKubeconfig, "K", migration.Dest.KubeconfigPath,
		"Path of the kubeconfig file of the destination PVC")
	flags.StringVarP(&migration.Dest.Context, FlagDestContext, "C", migration.Dest.Context,
		"Context in the kubeconfig file of the destination PVC")
	flags.StringVarP(&migration.Dest.Namespace, FlagDestNamespace, "N", migration.Dest.Namespace,
		"Namespace of the destination PVC")
	flags.StringVar(&migration.Dest.Name, FlagDest, migration.Dest.Name, "Destination PVC name")

	if err := cmd.MarkFlagRequired(FlagDest); err != nil {
		return fmt.Errorf("failed to mark flag %q as required: %w", FlagDest, err)
	}

	flags.StringVarP(&migration.Dest.Path, FlagDestPath, "P", migration.Dest.Path,
		"Filesystem path to migrate in the destination PVC")

	flags.BoolVarP(
		&migration.DeleteExtraneousFiles,
		FlagDestDeleteExtraneousFiles,
		"d",
		migration.DeleteExtraneousFiles,
		"Delete extraneous files on the destination using rsync's --delete flag",
	)
	flags.BoolVarP(&migration.IgnoreMounted, FlagIgnoreMounted, "i", migration.IgnoreMounted,
		"Do not fail if the source or destination PVC is mounted")
	flags.BoolVar(&migration.IgnoreSizes, FlagIgnoreSizes, migration.IgnoreSizes,
		"Do not fail if the destination PVC is smaller than the source PVC")
	flags.BoolVarP(&migration.NoChown, FlagNoChown, "o", migration.NoChown, "Omit chown during rsync")
	flags.StringVar(&migration.ID, FlagID, migration.ID, fmt.Sprintf(
		"Custom operation ID (lowercase alphanumeric with optional hyphens, max %d chars). "+
			"If not set, a random ID is generated. Used to identify the operation in 'status' and 'cleanup' commands",
		pvmigrate.MaxIDLength))
	flags.BoolVar(&migration.Detach, FlagDetach, migration.Detach,
		"Detach after the migration job starts running in the cluster. "+
			"The CLI will exit and the migration will continue in the background. "+
			"Use 'pv-migrate cleanup' to remove resources after completion")
	flags.BoolVarP(&migration.NoCleanup, FlagNoCleanup, "x", migration.NoCleanup, "Do not clean up after migration")
	flags.BoolVar(&migration.NoCleanupOnFailure, FlagNoCleanupOnFailure, migration.NoCleanupOnFailure,
		"Skip cleanup if the migration fails, leaving pods and resources on the cluster for inspection")
	flags.BoolVarP(&migration.ShowProgressBar, FlagShowProgressBar,
		"b", migration.ShowProgressBar, "Show a progress bar during migration")
	flags.Lookup(FlagShowProgressBar).DefValue = "true if stderr is a TTY"
	flags.BoolVarP(&migration.SourceMountReadWrite, FlagSourceMountReadWrite, "R", migration.SourceMountReadWrite,
		"Mount the source PVC in read-write mode")
	flags.StringSliceVarP(&options.strategies, FlagStrategies, "s", options.strategies,
		"Comma-separated list of strategies in order (available: "+
			strings.Join(util.ConvertStrings[string](pvmigrate.AllStrategies), ", ")+")",
	)
	flags.StringVarP(&options.keyAlgorithm, FlagSSHKeyAlgorithm, "a", options.keyAlgorithm,
		"SSH key algorithm, one of "+strings.Join(util.ConvertStrings[string](pvmigrate.KeyAlgorithms), ", "))
	flags.IntVar(&migration.SSHReverseTunnelPort, FlagSSHReverseTunnelPort, migration.SSHReverseTunnelPort,
		fmt.Sprintf(
			"Port opened on the source pod's loopback for the SSH reverse tunnel. Only used by the %s strategy",
			pvmigrate.Local,
		))
	flags.StringVarP(&migration.DestHostOverride, FlagDestHostOverride, "H", migration.DestHostOverride,
		"Override for the rsync destination host over SSH. "+
			"By default, determined by the strategy. "+
			"Has no effect for the mount and local strategies")
	flags.DurationVar(
		&migration.LoadBalancerTimeout,
		FlagLoadBalancerTimeout,
		migration.LoadBalancerTimeout,
		fmt.Sprintf(
			"Time to wait for the load balancer to receive an address before the %s strategy "+
				"falls back to the Service's node port",
			pvmigrate.LoadBalancer,
		),
	)
	flags.BoolVar(&migration.NoCompress, FlagNoCompress, migration.NoCompress,
		"Do not compress data during migration (disables rsync -z)")
	flags.BoolVar(&migration.NonRoot, FlagNonRoot, migration.NonRoot,
		"Run containers as non-root (removes SYS_CHROOT; required for restricted PodSecurity clusters). "+
			"Skips ownership and directory timestamp preservation (--no-o --no-g --omit-dir-times). "+
			"Migration will fail if the source PVC contains files not readable by the non-root user")

	flags.StringVar(&migration.RsyncExtraArgs, FlagRsyncExtraArgs, migration.RsyncExtraArgs,
		"Extra rsync flags appended to the rsync command (use at your own risk)")
	flags.BoolVar(&migration.Push, FlagRsyncPush, migration.Push,
		"Push mode: run rsync on the source side and sshd on the destination side. "+
			"Use when the source side cannot expose a service, e.g., behind a firewall or NAT. "+
			"Has no effect on the mount and local strategies")

	flags.DurationVarP(&migration.HelmTimeout, FlagHelmTimeout, "t", migration.HelmTimeout,
		"Helm install/uninstall timeout")
	flags.StringSliceVarP(&migration.HelmValuesFiles, FlagHelmValues, "f", migration.HelmValuesFiles,
		"Additional Helm values files (YAML file or URL, can specify multiple)")
	flags.StringSliceVar(&migration.HelmValues, FlagHelmSet, migration.HelmValues,
		"Additional Helm values (key1=val1,key2=val2)")
	flags.StringSliceVar(&migration.HelmStringValues, FlagHelmSetString, migration.HelmStringValues,
		"Additional Helm string values (key1=val1,key2=val2)")
	flags.StringSliceVar(&migration.HelmFileValues, FlagHelmSetFile, migration.HelmFileValues,
		"Additional Helm values from files (key1=path1,key2=path2)")

	return nil
}

// structuredLogsRequested reports whether this invocation logs machine-readable
// records, in which case plain-text blocks would corrupt the stream they share.
func structuredLogsRequested(cmd *cobra.Command) bool {
	format, err := cmd.Flags().GetString(FlagLogFormat)

	return err == nil && format == logFormatJSON
}

// colorOutputWanted reports whether the plain-text blocks written to the given
// writer should be colored: a terminal on the other end, no structured stream.
func colorOutputWanted(cmd *cobra.Command, writer io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}

	file, ok := writer.(*os.File)

	return ok && isatty.IsTerminal(file.Fd()) && !structuredLogsRequested(cmd)
}

func runMigration(cmd *cobra.Command, options *Options, writer io.Writer, logger *slog.Logger) error {
	options.Migration.Strategies = util.ConvertStrings[pvmigrate.Strategy](options.strategies)
	options.Migration.KeyAlgorithm = pvmigrate.KeyAlgorithm(options.keyAlgorithm)
	options.Migration.Writer = writer
	options.Migration.Logger = logger
	options.Migration.StructuredLogs = options.LogFormat == logFormatJSON
	options.Migration.ColorOutput = colorOutputWanted(cmd, writer)

	workingMsg := fmt.Sprintf("Migrating %s -> %s", options.Migration.Source.Name, options.Migration.Dest.Name)
	doneMsg := fmt.Sprintf("Migrated %s -> %s", options.Migration.Source.Name, options.Migration.Dest.Name)

	if options.Migration.Detach {
		doneMsg = fmt.Sprintf(
			"Detached migration %s -> %s",
			options.Migration.Source.Name,
			options.Migration.Dest.Name,
		)
	}

	// The public API already prefixes the error with "migration failed"; wrapping
	// it again here only doubled the prefix in the one line the user reads.
	return runWithTerminalStatus(
		cmd.Context(), writer, options.Migration.StructuredLogs, workingMsg, doneMsg,
		func(ctx context.Context) error {
			return pvmigrate.Run(ctx, options.Migration)
		},
	)
}

func runWithTerminalStatus(
	ctx context.Context, writer io.Writer, structuredLogs bool,
	workingMsg, doneMsg string, run func(context.Context) error,
) error {
	status := newTerminalStatus(writer, structuredLogs)
	ctx = console.WithStatus(ctx, status)

	if status != nil {
		// Clear progress immediately on cancellation so a second Ctrl-C during
		// cleanup does not strand a stale bar in the terminal.
		stop := context.AfterFunc(ctx, status.Idle)
		defer stop()
	}

	status.Working(workingMsg)

	err := run(ctx)
	status.Finish(ctx, err, doneMsg)

	return err
}

func newTerminalStatus(writer io.Writer, structuredLogs bool) *console.Status {
	file, ok := writer.(*os.File)
	if !ok || !console.StatusEnabled(isatty.IsTerminal(file.Fd()), structuredLogs) {
		return nil
	}

	return console.NewStatus(writer)
}

func buildLogger(logLevel, logFormat string, writer io.Writer, isATTY bool) (*slog.Logger, error) {
	var (
		level   slog.Level
		handler slog.Handler
	)

	if err := level.UnmarshalText([]byte(logLevel)); err != nil {
		return nil, fmt.Errorf("failed to parse log level: %w", err)
	}

	switch logFormat {
	case logFormatJSON:
		handler = slog.NewJSONHandler(writer, &slog.HandlerOptions{Level: level})
	case logFormatText:
		out := writer
		if isATTY {
			// A transfer paints a progress bar on this same terminal, and a
			// record printed on top of it corrupts both.
			out = console.EraseLineBefore(writer)
		}

		handler = narrate.NewHandler(tint.NewTextHandler(out, &tint.Options{
			Level:      level,
			TimeFormat: time.TimeOnly,
			NoColor:    !console.ForTerminal(isATTY, false),
		}))
	default:
		return nil, fmt.Errorf("unknown log format: %s", logFormat)
	}

	logger := slog.New(handler)

	slog.SetLogLoggerLevel(level)
	slog.SetDefault(logger)
	// What the Kubernetes client and Helm have to say is drawn under the step
	// that was running, as details: it is about that step, and it is not ours.
	klog.SetSlogLogger(narrate.Detail(logger, 1))

	return logger, nil
}
