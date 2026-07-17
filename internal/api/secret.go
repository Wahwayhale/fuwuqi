package api

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
)

const jwtSecretSize = 32

func loadOrCreateJWTSecret(dataDir string) ([]byte, error) {
	path := filepath.Join(dataDir, "auth.jwt.key")
	secret, err := os.ReadFile(path)
	if err == nil {
		if len(secret) != jwtSecretSize {
			return nil, fmt.Errorf("invalid JWT secret length: got %d, want %d", len(secret), jwtSecretSize)
		}
		return secret, nil
	}
	if !os.IsNotExist(err) {
		return nil, fmt.Errorf("read JWT secret: %w", err)
	}

	secret = make([]byte, jwtSecretSize)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("generate JWT secret: %w", err)
	}

	tmp, err := os.CreateTemp(dataDir, "auth.jwt.key.*")
	if err != nil {
		return nil, fmt.Errorf("create temporary JWT secret: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return nil, fmt.Errorf("secure temporary JWT secret: %w", err)
	}
	if _, err := tmp.Write(secret); err != nil {
		tmp.Close()
		return nil, fmt.Errorf("write JWT secret: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return nil, fmt.Errorf("sync JWT secret: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("close JWT secret: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		if existing, readErr := os.ReadFile(path); readErr == nil && len(existing) == jwtSecretSize {
			return existing, nil
		}
		return nil, fmt.Errorf("install JWT secret: %w", err)
	}

	return secret, nil
}
