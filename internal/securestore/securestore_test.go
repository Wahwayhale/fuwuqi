package securestore

import (
	"strings"
	"testing"
)

func TestProtectorRoundTripAndPersistence(t *testing.T) {
	dir := t.TempDir()
	first, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := first.Encrypt("env", "database-password")
	if err != nil {
		t.Fatal(err)
	}
	if !IsEncrypted(ciphertext) || strings.Contains(ciphertext, "database-password") {
		t.Fatalf("secret was not encrypted: %q", ciphertext)
	}

	second, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := second.Decrypt("env", ciphertext)
	if err != nil {
		t.Fatal(err)
	}
	if plaintext != "database-password" {
		t.Fatalf("got %q", plaintext)
	}
}

func TestProtectorRejectsWrongPurposeAndAcceptsLegacyPlaintext(t *testing.T) {
	protector, err := LoadOrCreate(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := protector.Encrypt("webhook", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := protector.Decrypt("env", ciphertext); err == nil {
		t.Fatal("expected purpose mismatch to fail")
	}
	legacy, err := protector.Decrypt("env", "legacy-plaintext")
	if err != nil || legacy != "legacy-plaintext" {
		t.Fatalf("legacy plaintext failed: value=%q err=%v", legacy, err)
	}
}
