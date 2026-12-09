package ssh_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gossh "golang.org/x/crypto/ssh"

	"github.com/utkuozdemir/pv-migrate/internal/ssh"
)

func TestCreateSSHKeyPair(t *testing.T) {
	t.Parallel()

	tests := []struct {
		algorithm string
		wantType  string
	}{
		{algorithm: "mldsa44-ed25519", wantType: gossh.KeyAlgoMLDSA44Ed25519},
		{algorithm: "ed25519", wantType: gossh.KeyAlgoED25519},
		{algorithm: "rsa", wantType: gossh.KeyAlgoRSA},
	}

	for _, tt := range tests {
		t.Run(tt.algorithm, func(t *testing.T) {
			t.Parallel()

			pubStr, privStr, err := ssh.CreateSSHKeyPair(tt.algorithm)
			require.NoError(t, err)

			pubKey, _, _, rest, err := gossh.ParseAuthorizedKey([]byte(pubStr))
			require.NoError(t, err)
			assert.Empty(t, rest)
			assert.Equal(t, tt.wantType, pubKey.Type())

			if tt.algorithm == "rsa" {
				cryptoPub, ok := pubKey.(gossh.CryptoPublicKey)
				require.True(t, ok)

				rsaPub, ok := cryptoPub.CryptoPublicKey().(*rsa.PublicKey)
				require.True(t, ok)
				assert.Equal(t, 3072, rsaPub.N.BitLen())
			}

			signer, err := gossh.ParsePrivateKey([]byte(privStr))
			require.NoError(t, err)
			assert.Equal(t, pubKey.Marshal(), signer.PublicKey().Marshal())

			payload := []byte("pv-migrate-ssh-key-roundtrip")

			var sig *gossh.Signature

			if tt.algorithm == "rsa" {
				algSigner, ok := signer.(gossh.AlgorithmSigner)
				require.True(t, ok)

				sig, err = algSigner.SignWithAlgorithm(rand.Reader, payload, gossh.KeyAlgoRSASHA256)
			} else {
				sig, err = signer.Sign(rand.Reader, payload)
			}

			require.NoError(t, err)
			require.NoError(t, pubKey.Verify(payload, sig))
		})
	}
}

func TestIdentityFilename(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "id_mldsa44_ed25519", ssh.IdentityFilename("mldsa44-ed25519"))
	assert.Equal(t, "id_ed25519", ssh.IdentityFilename("ed25519"))
	assert.Equal(t, "id_rsa", ssh.IdentityFilename("rsa"))
}

func TestFormatKnownHostsEntry(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "pv-migrate-sshd ssh-ed25519 AAAA\n",
		ssh.FormatKnownHostsEntry("pv-migrate-sshd", "ssh-ed25519 AAAA\n"))
}

func TestCreateSSHKeyPairRejectsUnsupportedAlgorithm(t *testing.T) {
	t.Parallel()

	pubStr, privStr, err := ssh.CreateSSHKeyPair("dsa")
	require.ErrorContains(t, err, "unsupported key algorithm: dsa")
	assert.Empty(t, pubStr)
	assert.Empty(t, privStr)
}

func TestFixedHostKeyCallback(t *testing.T) {
	t.Parallel()

	p256Key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	p256Signer, err := gossh.NewSignerFromKey(p256Key)
	require.NoError(t, err)

	for _, alg := range []string{"mldsa44-ed25519", "ed25519", "rsa"} {
		t.Run(alg, func(t *testing.T) {
			t.Parallel()

			userPubStr, userPrivStr, err := ssh.CreateSSHKeyPair(alg)
			require.NoError(t, err)
			userSigner, err := gossh.ParsePrivateKey([]byte(userPrivStr))
			require.NoError(t, err)

			hostPubStr, hostPrivStr, err := ssh.CreateSSHKeyPair(alg)
			require.NoError(t, err)
			hostSigner, err := gossh.ParsePrivateKey([]byte(hostPrivStr))
			require.NoError(t, err)

			goodCb, goodAlgos, err := ssh.FixedHostKeyCallback(hostPubStr)
			require.NoError(t, err)

			otherPubStr, _, err := ssh.CreateSSHKeyPair(alg)
			require.NoError(t, err)
			badCb, badAlgos, err := ssh.FixedHostKeyCallback(otherPubStr)
			require.NoError(t, err)

			serverCfg := testServerConfig(userPubStr, hostSigner, p256Signer)

			err = runPipeHandshake(serverCfg, &gossh.ClientConfig{
				User:              "root",
				Auth:              []gossh.AuthMethod{gossh.PublicKeys(userSigner)},
				HostKeyCallback:   goodCb,
				HostKeyAlgorithms: goodAlgos,
			})
			require.NoError(t, err)

			err = runPipeHandshake(serverCfg, &gossh.ClientConfig{
				User:              "root",
				Auth:              []gossh.AuthMethod{gossh.PublicKeys(userSigner)},
				HostKeyCallback:   badCb,
				HostKeyAlgorithms: badAlgos,
			})
			require.Error(t, err)
		})
	}
}

func TestFixedHostKeyCallbackRejectsInvalidInput(t *testing.T) {
	t.Parallel()

	_, _, err := ssh.FixedHostKeyCallback("not-a-key")
	require.ErrorContains(t, err, "failed to parse public key")

	pubStr, _, err := ssh.CreateSSHKeyPair("ed25519")
	require.NoError(t, err)

	_, _, err = ssh.FixedHostKeyCallback(pubStr + "extra-line\n")
	require.ErrorContains(t, err, "unexpected trailing data")
}

func testServerConfig(userPubStr string, hostSigners ...gossh.Signer) *gossh.ServerConfig {
	cfg := &gossh.ServerConfig{
		PublicKeyCallback: func(_ gossh.ConnMetadata, key gossh.PublicKey) (*gossh.Permissions, error) {
			if string(gossh.MarshalAuthorizedKey(key)) == userPubStr {
				return &gossh.Permissions{}, nil
			}

			return nil, errors.New("unauthorized")
		},
	}

	for _, s := range hostSigners {
		cfg.AddHostKey(s)
	}

	return cfg
}

func runPipeHandshake(serverCfg *gossh.ServerConfig, clientCfg *gossh.ClientConfig) error {
	serverConn, clientConn, err := osPipeConnPair()
	if err != nil {
		return err
	}

	serverDone := make(chan struct{})

	go func() {
		defer close(serverDone)
		defer func() { _ = serverConn.Close() }()

		sc, chans, reqs, srvErr := gossh.NewServerConn(serverConn, serverCfg)
		if srvErr != nil {
			return
		}
		defer func() { _ = sc.Close() }()

		go gossh.DiscardRequests(reqs)

		for ch := range chans {
			_ = ch.Reject(gossh.Prohibited, "no channels")
		}
	}()

	cc, chans, reqs, err := gossh.NewClientConn(clientConn, "pipe", clientCfg)
	if err == nil {
		go gossh.DiscardRequests(reqs)
		go func() {
			for ch := range chans {
				_ = ch.Reject(gossh.Prohibited, "no channels")
			}
		}()

		_ = cc.Close()
	}

	_ = clientConn.Close()

	<-serverDone

	return err //nolint:wrapcheck
}

type pipeConn struct {
	r *os.File
	w *os.File
}

func osPipeConnPair() (*pipeConn, *pipeConn, error) {
	r1, w1, err := os.Pipe()
	if err != nil {
		return nil, nil, err //nolint:wrapcheck
	}

	r2, w2, err := os.Pipe()
	if err != nil {
		_ = r1.Close()
		_ = w1.Close()

		return nil, nil, err //nolint:wrapcheck
	}

	return &pipeConn{r: r1, w: w2}, &pipeConn{r: r2, w: w1}, nil
}

func (p *pipeConn) Read(b []byte) (int, error)  { return p.r.Read(b) }  //nolint:wrapcheck
func (p *pipeConn) Write(b []byte) (int, error) { return p.w.Write(b) } //nolint:wrapcheck
func (p *pipeConn) Close() error                { return errors.Join(p.r.Close(), p.w.Close()) }

func (p *pipeConn) LocalAddr() net.Addr { return &net.UnixAddr{Net: "pipe", Name: "pipe"} }

func (p *pipeConn) RemoteAddr() net.Addr             { return &net.UnixAddr{Net: "pipe", Name: "pipe"} }
func (p *pipeConn) SetDeadline(time.Time) error      { return nil }
func (p *pipeConn) SetReadDeadline(time.Time) error  { return nil }
func (p *pipeConn) SetWriteDeadline(time.Time) error { return nil }
