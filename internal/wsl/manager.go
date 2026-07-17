package wsl

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"time"
)

const distName = "HomeServ"

const defaultTimeout = 60 * time.Second

type Manager struct{}

func NewManager() *Manager {
	return &Manager{}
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
	return m.RunContext(context.Background(), command)
}

func (m *Manager) RunContext(ctx context.Context, command string) (string, error) {
	return m.RunContextWithTimeout(ctx, defaultTimeout, command)
}

func (m *Manager) RunWithTimeout(timeout time.Duration, command string) (string, error) {
	return m.RunContextWithTimeout(context.Background(), timeout, command)
}

func (m *Manager) RunContextWithTimeout(parent context.Context, timeout time.Duration, command string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "wsl.exe", "-d", distName, "--", "bash", "-c", command)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("wsl run failed: %s: %w", string(out), err)
	}
	return string(out), nil
}

func (m *Manager) RunArgs(executable string, args ...string) (string, error) {
	return m.RunArgsContext(context.Background(), executable, args...)
}

func (m *Manager) RunArgsContext(ctx context.Context, executable string, args ...string) (string, error) {
	return m.RunArgsContextWithTimeout(ctx, defaultTimeout, executable, args...)
}

func (m *Manager) RunArgsWithTimeout(timeout time.Duration, executable string, args ...string) (string, error) {
	return m.RunArgsContextWithTimeout(context.Background(), timeout, executable, args...)
}

func (m *Manager) RunArgsContextWithTimeout(parent context.Context, timeout time.Duration, executable string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmdArgs := append([]string{"-d", distName, "--", executable}, args...)
	cmd := exec.CommandContext(ctx, "wsl.exe", cmdArgs...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("wsl execute %s failed: %s: %w", executable, string(out), err)
	}
	return string(out), nil
}

func (m *Manager) WriteFile(path string, data []byte, mode uint32) error {
	return m.WriteFileContext(context.Background(), path, data, mode)
}

func (m *Manager) WriteFileContext(parent context.Context, path string, data []byte, mode uint32) error {
	ctx, cancel := context.WithTimeout(parent, defaultTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "wsl.exe", "-d", distName, "--", "tee", path)
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stdout = io.Discard
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("write WSL file %s failed: %s: %w", path, stderr.String(), err)
	}
	if _, err := m.RunArgsContext(ctx, "chmod", fmt.Sprintf("%o", mode), path); err != nil {
		return fmt.Errorf("set WSL file mode: %w", err)
	}
	return nil
}

func (m *Manager) WindowsPath(path string) (string, error) {
	return m.WindowsPathContext(context.Background(), path)
}

func (m *Manager) WindowsPathContext(ctx context.Context, path string) (string, error) {
	out, err := m.RunArgsContext(ctx, "wslpath", "-a", "-u", path)
	if err != nil {
		return "", err
	}
	return string(bytes.TrimSpace([]byte(out))), nil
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
