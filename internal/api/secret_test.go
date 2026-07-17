package api

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestJWTSecretPersists(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	first, err := loadOrCreateJWTSecret(dir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := loadOrCreateJWTSecret(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != jwtSecretSize || !bytes.Equal(first, second) {
		t.Fatal("JWT secret was not persisted")
	}
}

func TestJWTSecretRejectsCorruptFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "auth.jwt.key"), []byte("short"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateJWTSecret(dir); err == nil {
		t.Fatal("expected corrupt JWT secret to be rejected")
	}
}
