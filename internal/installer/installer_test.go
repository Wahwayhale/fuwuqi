package installer

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyFileSHA256(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "artifact.bin")
	content := []byte("homeserv test artifact")
	if err := os.WriteFile(path, content, 0644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	want := hex.EncodeToString(sum[:])

	if err := verifyFileSHA256(path, want); err != nil {
		t.Fatalf("verify matching file: %v", err)
	}
	if err := verifyFileSHA256(path, strings.ToUpper(want)); err != nil {
		t.Fatalf("verify with uppercase hex: %v", err)
	}

	other := sha256.Sum256([]byte("different content"))
	err := verifyFileSHA256(path, hex.EncodeToString(other[:]))
	if err == nil || !strings.Contains(err.Error(), "SHA256 mismatch") {
		t.Fatalf("verify mismatch error = %v, want SHA256 mismatch", err)
	}

	if err := verifyFileSHA256(filepath.Join(dir, "missing.bin"), want); err == nil {
		t.Fatal("verify missing file: expected error")
	}
}
