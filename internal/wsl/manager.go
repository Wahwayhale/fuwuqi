package wsl

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"time"
)

const distName = "HomeServ"

type Manager struct {
	timeout time.Duration
}

func NewManager() *Manager {
	return &Manager{timeout: 60 * time.Second}
}

func (m *Manager) IsAvailable() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "wsl.exe", "--status")
	return cmd.Run() == nil
}

func (m *Manager) DistExists() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "wsl.exe", "-l", "-q").Output()
	return bytes.Contains(out, []byte(distName))
}

func (m *Manager) Import(installDir, rootfsPath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "wsl.exe",
		"--import", distName,
		installDir,
		rootfsPath,
		"--version", "2",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("wsl import failed: %s: %w", string(out), err)
	}
	return nil
}

func (m *Manager) Unregister() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "wsl.exe", "--unregister", distName)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("wsl unregister failed: %s: %w", string(out), err)
	}
	return nil
}

func (m *Manager) Run(command string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), m.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "wsl.exe", "-d", distName, "--", "bash", "-c", command)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("wsl run failed: %s: %w", stderr.String(), err)
	}
	return stdout.String(), nil
}

func (m *Manager) Start() error {
	_, err := m.Run("echo started")
	return err
}

func (m *Manager) Stop() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "wsl.exe", "-t", distName)
	return cmd.Run()
}

func (m *Manager) SetTimeout(d time.Duration) {
	m.timeout = d
}