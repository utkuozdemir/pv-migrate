package ssh

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"
)

const (
	mldsa44Ed25519KeyAlgorithm = "mldsa44-ed25519"
	rsaKeyAlgorithm            = "rsa"
	ed25519KeyAlgorithm        = "ed25519"

	rsaKeyLengthBits = 3072
)

func CreateSSHKeyPair(keyAlgorithm string) (string, string, error) {
	switch keyAlgorithm {
	case mldsa44Ed25519KeyAlgorithm:
		privateKey, err := ssh.GenerateCompositeKey(ssh.KeyAlgoMLDSA44Ed25519)
		if err != nil {
			return "", "", fmt.Errorf("failed to generate mldsa44-ed25519 key pair: %w", err)
		}

		return marshalKeyPair(privateKey.Public(), privateKey)
	case rsaKeyAlgorithm:
		privateKey, err := rsa.GenerateKey(rand.Reader, rsaKeyLengthBits)
		if err != nil {
			return "", "", fmt.Errorf("failed to generate rsa key pair: %w", err)
		}

		return marshalKeyPair(&privateKey.PublicKey, privateKey)
	case ed25519KeyAlgorithm:
		publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return "", "", fmt.Errorf("failed to generate ed25519 key pair: %w", err)
		}

		return marshalKeyPair(publicKey, privateKey)
	default:
		return "", "", fmt.Errorf("unsupported key algorithm: %s", keyAlgorithm)
	}
}

// IdentityFilename returns the OpenSSH default identity filename for keyAlgorithm
// (OpenSSH uses underscores in ~/.ssh/id_mldsa44_ed25519).
func IdentityFilename(keyAlgorithm string) string {
	return "id_" + strings.ReplaceAll(keyAlgorithm, "-", "_")
}

// FormatKnownHostsEntry formats a single known_hosts line for hostAlias and publicKey.
func FormatKnownHostsEntry(hostAlias, publicKey string) string {
	return hostAlias + " " + strings.TrimSpace(publicKey) + "\n"
}

// FixedHostKeyCallback parses an authorized_keys public key line and returns a
// HostKeyCallback that accepts only that host key along with the matching
// HostKeyAlgorithms list for gossh.ClientConfig.
func FixedHostKeyCallback(authorizedKey string) (ssh.HostKeyCallback, []string, error) {
	pub, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(authorizedKey))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to parse public key: %w", err)
	}

	if len(rest) > 0 {
		return nil, nil, errors.New("unexpected trailing data in public key")
	}

	algos := []string{pub.Type()}
	if pub.Type() == ssh.KeyAlgoRSA {
		algos = []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	}

	return ssh.FixedHostKey(pub), algos, nil
}

func marshalKeyPair(publicKey crypto.PublicKey, privateKey crypto.PrivateKey) (string, string, error) {
	privateKeyPEM, err := ssh.MarshalPrivateKey(privateKey, "")
	if err != nil {
		return "", "", fmt.Errorf("failed to marshal private key: %w", err)
	}

	pub, err := ssh.NewPublicKey(publicKey)
	if err != nil {
		return "", "", fmt.Errorf("failed to generate public key: %w", err)
	}

	return string(ssh.MarshalAuthorizedKey(pub)), string(pem.EncodeToMemory(privateKeyPEM)), nil
}
