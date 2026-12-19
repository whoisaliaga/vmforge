package pipeline

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
)

type buildKey struct {
	PrivateKeyPath string
	PublicKey      string
	Fingerprint    string
}

func generateBuildKey(workDir string) (buildKey, error) {
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return buildKey{}, fmt.Errorf("create key work directory: %w", err)
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return buildKey{}, fmt.Errorf("generate ephemeral build key: %w", err)
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		return buildKey{}, fmt.Errorf("encode ephemeral build key: %w", err)
	}
	privatePEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER})
	privateKeyPath := filepath.Join(workDir, "id_ed25519")
	file, err := os.OpenFile(privateKeyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return buildKey{}, fmt.Errorf("create ephemeral build private key: %w", err)
	}
	if _, err := file.Write(privatePEM); err != nil {
		_ = file.Close()
		_ = os.Remove(privateKeyPath)
		return buildKey{}, fmt.Errorf("write ephemeral build private key: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(privateKeyPath)
		return buildKey{}, fmt.Errorf("close ephemeral build private key: %w", err)
	}

	sshPublic, err := ssh.NewPublicKey(public)
	if err != nil {
		_ = os.Remove(privateKeyPath)
		return buildKey{}, fmt.Errorf("encode ephemeral build public key: %w", err)
	}
	return buildKey{
		PrivateKeyPath: privateKeyPath,
		PublicKey:      strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPublic))),
		Fingerprint:    ssh.FingerprintSHA256(sshPublic),
	}, nil
}

func newInstanceID() (string, error) {
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("generate instance ID: %w", err)
	}
	return "i-" + hex.EncodeToString(random), nil
}
