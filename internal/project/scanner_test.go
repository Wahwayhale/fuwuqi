package project

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanDoesNotClaimUnsupportedComposeProject(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "compose.yml"), []byte("services: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := Scan(dir)
	if err != nil {
		t.Fatal(err)
	}
	if result.Type != TypeUnknown {
		t.Fatalf("type = %q, want unknown", result.Type)
	}
}

func TestScanPrefersDockerfile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM alpine\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"scripts":{"start":"node index.js"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := Scan(dir)
	if err != nil {
		t.Fatal(err)
	}
	if result.Type != TypeDocker {
		t.Fatalf("type = %q, want docker", result.Type)
	}
}
