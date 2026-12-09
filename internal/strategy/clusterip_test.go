package strategy

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gossh "golang.org/x/crypto/ssh"
	v1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"

	"github.com/utkuozdemir/pv-migrate/internal/k8s"
	"github.com/utkuozdemir/pv-migrate/internal/migration"
	"github.com/utkuozdemir/pv-migrate/internal/pvc"
	"github.com/utkuozdemir/pv-migrate/internal/rsync"
	"github.com/utkuozdemir/pv-migrate/internal/ssh"
)

func TestClusterIPCanDoSameCluster(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	sourceNS := "namespace1"
	sourcePVC := "pvc1"
	sourcePod := "pod1"
	sourceNode := "node1"
	sourceModes := []v1.PersistentVolumeAccessMode{v1.ReadWriteOnce}

	destNS := "namespace2"
	destPvc := "pvc2"
	destPod := "pod2"
	destNode := "node2"
	destModes := []v1.PersistentVolumeAccessMode{v1.ReadWriteOnce}

	pvcA := buildTestPVC(sourceNS, sourcePVC, sourceModes...)
	pvcB := buildTestPVC(destNS, destPvc, destModes...)
	podA := buildTestPod(sourceNS, sourcePod, sourceNode, sourcePVC)
	podB := buildTestPod(destNS, destPod, destNode, destPvc)
	c := buildTestClient(pvcA, pvcB, podA, podB)
	src, _ := pvc.New(ctx, c, sourceNS, sourcePVC)
	dst, _ := pvc.New(ctx, c, destNS, destPvc)

	mig := migration.Migration{
		SourceInfo: src,
		DestInfo:   dst,
	}

	s := ClusterIP{}
	canDo := s.cannotDoReason(&mig) == ""
	assert.True(t, canDo)
}

func TestBuildClusterIPHelmValsPinsDistinctHostKey(t *testing.T) {
	t.Parallel()

	cli := &k8s.ClusterClient{RestConfig: &rest.Config{Host: "https://127.0.0.1:6443"}, KubeClient: fake.NewClientset()}
	mig := &migration.Migration{
		Request: &migration.Request{
			KeyAlgorithm: "mldsa44-ed25519",
			Source:       migration.PVCInfo{Path: "/source/"},
			Dest:         migration.PVCInfo{Path: "/dest/"},
			Writer:       io.Discard,
		},
		SourceInfo: &pvc.Info{ClusterClient: cli, Claim: &v1.PersistentVolumeClaim{Namespace: "ns1", Name: "src"}},
		DestInfo:   &pvc.Info{ClusterClient: cli, Claim: &v1.PersistentVolumeClaim{Namespace: "ns2", Name: "dst"}},
	}

	vals, _, err := buildClusterIPHelmVals(mig, resolveTopology(mig), "pv-migrate-op", slog.New(slog.DiscardHandler))
	require.NoError(t, err)

	sshdVals, ok := vals[sshdComponent].(map[string]any)
	require.True(t, ok)
	rsyncVals, ok := vals[rsyncComponent].(map[string]any)
	require.True(t, ok)

	hostPriv, ok := sshdVals["hostKey"].(string)
	require.True(t, ok)
	assert.NotEmpty(t, hostPriv)
	assert.NotEqual(t, rsyncVals["privateKey"], hostPriv, "host key must be distinct from user key")

	hostSigner, err := gossh.ParsePrivateKey([]byte(hostPriv))
	require.NoError(t, err)

	wantKnownHosts := ssh.FormatKnownHostsEntry(
		rsync.HostKeyAlias,
		string(gossh.MarshalAuthorizedKey(hostSigner.PublicKey())),
	)

	assert.Equal(t, "/tmp/id_mldsa44_ed25519", rsyncVals["privateKeyMountPath"])
	assert.Equal(t, wantKnownHosts, rsyncVals["knownHosts"])
}
