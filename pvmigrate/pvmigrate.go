package pvmigrate

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/utkuozdemir/pv-migrate/internal/migration"
	"github.com/utkuozdemir/pv-migrate/internal/migrator"
	"github.com/utkuozdemir/pv-migrate/internal/opid"
	"github.com/utkuozdemir/pv-migrate/internal/strategy"
	"github.com/utkuozdemir/pv-migrate/internal/util"
)

// Strategy identifies a migration strategy.
type Strategy string

const (
	Mount        Strategy = "mount"
	ClusterIP    Strategy = "clusterip"
	LoadBalancer Strategy = "loadbalancer"
	NodePort     Strategy = "nodeport"
	Local        Strategy = "local"
)

// KeyAlgorithm identifies an SSH key algorithm.
type KeyAlgorithm string

const (
	MLDSA44Ed25519 KeyAlgorithm = "mldsa44-ed25519"
	Ed25519        KeyAlgorithm = "ed25519"
	RSA            KeyAlgorithm = "rsa"
)

const (
	defaultHelmTimeout         = 1 * time.Minute
	defaultLoadBalancerTimeout = 2 * time.Minute
	defaultPath                = "/"
	// DefaultPrefix is the default global prefix for backup/restore operations in the bucket.
	DefaultPrefix = "pv-migrate"
	// DefaultSSHReverseTunnelPort is the default port opened on the source pod's loopback
	// interface for the SSH reverse tunnel. Chosen below the IANA ephemeral range (49152–65535)
	// and below the typical Linux ephemeral range (32768–60999) to minimise collision risk.
	DefaultSSHReverseTunnelPort = 22000
)

// MaxIDLength is the longest operation identifier that can be used. The
// identifier ends up in the name of the Helm release and of every resource the
// release creates, and the limit is what keeps the longest of those acceptable to
// both Helm and Kubernetes.
const MaxIDLength = opid.MaxLength

var (
	DefaultStrategies = []Strategy{Mount, ClusterIP, LoadBalancer}
	AllStrategies     = []Strategy{Mount, ClusterIP, LoadBalancer, NodePort, Local}
	KeyAlgorithms     = []KeyAlgorithm{MLDSA44Ed25519, Ed25519, RSA}
)

// PVC identifies a PersistentVolumeClaim to migrate data from or to.
type PVC struct {
	KubeconfigPath string
	Context        string
	Namespace      string
	Name           string
	Path           string
}

// Migration holds all configuration for a PVC data migration.
type Migration struct {
	// ID is an optional custom migration identifier. When empty, a petname-style
	// identifier (e.g. "fuzzy-panda") is generated automatically. The value must be
	// lowercase alphanumeric with optional hyphens, not start or end with a hyphen,
	// and be at most MaxIDLength characters long. The ID becomes part of Helm release
	// names and Kubernetes resource names, so it must be DNS-compatible.
	ID string

	// ImageTag is the default Docker image tag for the rsync and sshd containers.
	// When non-empty, it is injected as the lowest-priority Helm value so that
	// user overrides via HelmValues still take precedence.
	// Leave empty to use the chart's default (latest).
	ImageTag string

	// ChartVersion overrides the version and appVersion fields in the embedded
	// Helm chart metadata. When non-empty, this version is visible in helm list
	// output. Leave empty to use the chart's built-in version.
	ChartVersion string

	Source PVC
	Dest   PVC

	DeleteExtraneousFiles bool
	IgnoreMounted         bool
	IgnoreSizes           bool
	NoChown               bool
	Detach                bool
	Push                  bool
	NoCleanup             bool
	NoCleanupOnFailure    bool
	ShowProgressBar       bool
	SourceMountReadWrite  bool
	NoCompress            bool
	NonRoot               bool
	RsyncExtraArgs        string

	KeyAlgorithm         KeyAlgorithm
	SSHReverseTunnelPort int
	Strategies           []Strategy
	DestHostOverride     string
	HelmTimeout          time.Duration
	LoadBalancerTimeout  time.Duration
	HelmValuesFiles      []string
	HelmValues           []string
	HelmFileValues       []string
	HelmStringValues     []string

	Writer io.Writer
	Logger *slog.Logger

	// StructuredLogs reports that Logger writes machine-readable records to the
	// same stream as Writer. Set it to keep plain-text blocks such as the failure
	// summary out of that stream; the same information is logged instead.
	StructuredLogs bool

	// ColorOutput colors the plain-text report blocks semantically. Set it only
	// when Writer is a terminal.
	ColorOutput bool
}

// Run executes the migration.
//
// When every requested strategy declines or fails, the returned error's message
// stays a single line, and the per-strategy errors are reachable through the
// standard unwrap tree, so errors.Is and errors.As can inspect them.
func Run(ctx context.Context, migration Migration) error {
	migration.ApplyDefaults()

	if migration.ID != "" {
		if err := opid.Validate(migration.ID); err != nil {
			return err
		}
	}

	if p := migration.SSHReverseTunnelPort; p < 1 || p > 65535 {
		return fmt.Errorf("invalid ssh-reverse-tunnel-port %d: must be between 1 and 65535", p)
	}

	if err := strategy.ValidatePaths(migration.Source.Path, migration.Dest.Path); err != nil {
		return err
	}

	req := toInternalRequest(&migration)

	if err := migrator.New().Run(ctx, req, migration.Logger); err != nil {
		return fmt.Errorf("migration failed: %w", err)
	}

	return nil
}

// ApplyDefaults fills zero-value fields with sensible defaults.
// A zero-value Migration is fully functional after calling ApplyDefaults.
func (m *Migration) ApplyDefaults() {
	if m.Source.Path == "" {
		m.Source.Path = defaultPath
	}

	if m.Dest.Path == "" {
		m.Dest.Path = defaultPath
	}

	if len(m.Strategies) == 0 {
		m.Strategies = DefaultStrategies
	}

	if m.KeyAlgorithm == "" {
		m.KeyAlgorithm = MLDSA44Ed25519
	}

	if m.SSHReverseTunnelPort == 0 {
		m.SSHReverseTunnelPort = DefaultSSHReverseTunnelPort
	}

	if m.HelmTimeout == 0 {
		m.HelmTimeout = defaultHelmTimeout
	}

	if m.LoadBalancerTimeout == 0 {
		m.LoadBalancerTimeout = defaultLoadBalancerTimeout
	}

	if m.Writer == nil {
		m.Writer = os.Stderr
	}

	if m.Logger == nil {
		m.Logger = slog.New(slog.DiscardHandler)
	}
}

func toInternalRequest(mig *Migration) *migration.Request {
	return &migration.Request{
		ID:           mig.ID,
		ImageTag:     mig.ImageTag,
		ChartVersion: mig.ChartVersion,
		Source: migration.PVCInfo{
			KubeconfigPath: mig.Source.KubeconfigPath,
			Context:        mig.Source.Context,
			Namespace:      mig.Source.Namespace,
			Name:           mig.Source.Name,
			Path:           mig.Source.Path,
		},
		Dest: migration.PVCInfo{
			KubeconfigPath: mig.Dest.KubeconfigPath,
			Context:        mig.Dest.Context,
			Namespace:      mig.Dest.Namespace,
			Name:           mig.Dest.Name,
			Path:           mig.Dest.Path,
		},
		DeleteExtraneousFiles: mig.DeleteExtraneousFiles,
		IgnoreMounted:         mig.IgnoreMounted,
		IgnoreSizes:           mig.IgnoreSizes,
		NoChown:               mig.NoChown,
		Detach:                mig.Detach,
		Push:                  mig.Push,
		NoCleanup:             mig.NoCleanup,
		NoCleanupOnFailure:    mig.NoCleanupOnFailure,
		ShowProgressBar:       mig.ShowProgressBar,
		SourceMountReadWrite:  mig.SourceMountReadWrite,
		NoCompress:            mig.NoCompress,
		NonRoot:               mig.NonRoot,
		RsyncExtraArgs:        mig.RsyncExtraArgs,
		KeyAlgorithm:          string(mig.KeyAlgorithm),
		SSHReverseTunnelPort:  mig.SSHReverseTunnelPort,
		Strategies:            util.ConvertStrings[string](mig.Strategies),
		DestHostOverride:      mig.DestHostOverride,
		HelmTimeout:           mig.HelmTimeout,
		LoadBalancerTimeout:   mig.LoadBalancerTimeout,
		HelmValuesFiles:       mig.HelmValuesFiles,
		HelmValues:            mig.HelmValues,
		HelmFileValues:        mig.HelmFileValues,
		HelmStringValues:      mig.HelmStringValues,
		Writer:                mig.Writer,
		StructuredLogs:        mig.StructuredLogs,
		ColorOutput:           mig.ColorOutput,
	}
}
