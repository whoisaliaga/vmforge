package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestGenerateBuildKey(t *testing.T) {
	workDir := t.TempDir()
	key, err := generateBuildKey(workDir)
	if err != nil {
		t.Fatalf("generateBuildKey() error = %v", err)
	}
	if key.PrivateKeyPath != filepath.Join(workDir, "id_ed25519") {
		t.Errorf("private key path = %q", key.PrivateKeyPath)
	}
	info, err := os.Stat(key.PrivateKeyPath)
	if err != nil {
		t.Fatalf("stat private key: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("private key mode = %04o, want 0600", got)
	}
	privatePEM, err := os.ReadFile(key.PrivateKeyPath)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.ParsePrivateKey(privatePEM)
	if err != nil {
		t.Fatalf("ssh.ParsePrivateKey() error = %v", err)
	}
	publicKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(key.PublicKey))
	if err != nil {
		t.Fatalf("public key is not an authorized_keys line: %v", err)
	}
	if string(ssh.MarshalAuthorizedKey(publicKey)) != key.PublicKey+"\n" {
		t.Errorf("public key = %q, want canonical authorized_keys encoding", key.PublicKey)
	}
	if got, want := key.Fingerprint, ssh.FingerprintSHA256(publicKey); got != want {
		t.Errorf("fingerprint = %q, want %q", got, want)
	}
	if !strings.HasPrefix(key.Fingerprint, "SHA256:") {
		t.Errorf("fingerprint = %q, want SHA256 prefix", key.Fingerprint)
	}
	if ssh.FingerprintSHA256(signer.PublicKey()) != key.Fingerprint {
		t.Error("private and public key fingerprints differ")
	}
	instanceID, err := newInstanceID()
	if err != nil {
		t.Fatalf("newInstanceID() error = %v", err)
	}
	if !strings.HasPrefix(instanceID, "i-") || len(instanceID) != 34 {
		t.Errorf("instance ID = %q, want i- followed by 32 hex characters", instanceID)
	}
}
