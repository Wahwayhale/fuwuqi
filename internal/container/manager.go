package container

import (
	"fmt"
	"strings"

	"github.com/homeserv/homeserv/internal/wsl"
)

type Manager struct {
	wsl *wsl.Manager
}

func NewManager(w *wsl.Manager) *Manager {
	return &Manager{wsl: w}
}

type CreateOpts struct {
	Name         string
	Image        string
	Port         int
	MemoryMB     int
	DiskGB       int
	CPULimit     float64
	EnvVars      map[string]string
	Volumes      map[string]string
	Network      string
	Command      []string
	WorkDir      string
}

func (m *Manager) Build(contextPath, dockerfilePath, tag string) (string, error) {
	cmd := fmt.Sprintf("nerdctl build -t %s", tag)
	if dockerfilePath != "" {
		cmd += fmt.Sprintf(" -f %s", dockerfilePath)
	}
	cmd += fmt.Sprintf(" %s", contextPath)

	out, err := m.wsl.Run(cmd)
	if err != nil {
		return "", fmt.Errorf("build image: %w\n%s", err, out)
	}
	return tag, nil
}

func (m *Manager) Create(opts CreateOpts) (string, error) {
	args := []string{"nerdctl run -d"}

	args = append(args, fmt.Sprintf("--name %s", opts.Name))

	if opts.MemoryMB > 0 {
		args = append(args, fmt.Sprintf("--memory=%dm", opts.MemoryMB))
	}

	if opts.CPULimit > 0 {
		args = append(args, fmt.Sprintf("--cpus=%.1f", opts.CPULimit))
	}

	if opts.Network != "" {
		args = append(args, fmt.Sprintf("--network %s", opts.Network))
	} else {
		args = append(args, "--network homeserv_internal")
	}

	if opts.Port > 0 {
		args = append(args, fmt.Sprintf("-p %d:%d", opts.Port, opts.Port))
	}

	for k, v := range opts.EnvVars {
		args = append(args, fmt.Sprintf("-e %s=%s", k, v))
	}

	for src, dst := range opts.Volumes {
		args = append(args, fmt.Sprintf("-v %s:%s", src, dst))
	}

	if opts.WorkDir != "" {
		args = append(args, fmt.Sprintf("-w %s", opts.WorkDir))
	}

	args = append(args, opts.Image)

	if len(opts.Command) > 0 {
		args = append(args, strings.Join(opts.Command, " "))
	}

	cmd := strings.Join(args, " ")
	out, err := m.wsl.Run(cmd)
	if err != nil {
		return "", fmt.Errorf("create container: %w\n%s", err, out)
	}

	containerID := strings.TrimSpace(out)
	if len(containerID) > 12 {
		containerID = containerID[:12]
	}
	return containerID, nil
}

func (m *Manager) Start(containerID string) error {
	_, err := m.wsl.Run(fmt.Sprintf("nerdctl start %s", containerID))
	return err
}

func (m *Manager) Stop(containerID string) error {
	_, err := m.wsl.Run(fmt.Sprintf("nerdctl stop %s", containerID))
	return err
}

func (m *Manager) Restart(containerID string) error {
	_, err := m.wsl.Run(fmt.Sprintf("nerdctl restart %s", containerID))
	return err
}

func (m *Manager) Remove(containerID string) error {
	_, err := m.wsl.Run(fmt.Sprintf("nerdctl rm -f %s", containerID))
	return err
}

func (m *Manager) Logs(containerID string, tail int) (string, error) {
	cmd := fmt.Sprintf("nerdctl logs %s", containerID)
	if tail > 0 {
		cmd = fmt.Sprintf("nerdctl logs --tail %d %s", tail, containerID)
	}
	out, err := m.wsl.Run(cmd)
	if err != nil {
		return "", err
	}
	return out, nil
}

func (m *Manager) Inspect(containerID string) (string, error) {
	out, err := m.wsl.Run(fmt.Sprintf("nerdctl inspect %s", containerID))
	if err != nil {
		return "", err
	}
	return out, nil
}

func (m *Manager) IsRunning(containerID string) bool {
	out, err := m.wsl.Run(fmt.Sprintf("nerdctl ps -q -f id=%s", containerID))
	if err != nil {
		return false
	}
	return strings.TrimSpace(out) != ""
}

func (m *Manager) List() ([]string, error) {
	out, err := m.wsl.Run("nerdctl ps -a --format '{{.ID}}'")
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var ids []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			ids = append(ids, line)
		}
	}
	return ids, nil
}

func (m *Manager) Pull(image string) error {
	_, err := m.wsl.Run(fmt.Sprintf("nerdctl pull %s", image))
	return err
}

func (m *Manager) CreateNetwork(name string) error {
	_, err := m.wsl.Run(fmt.Sprintf("nerdctl network create %s", name))
	if err != nil && !strings.Contains(err.Error(), "already exists") {
		return err
	}
	return nil
}

func (m *Manager) CreateVolume(name string) error {
	_, err := m.wsl.Run(fmt.Sprintf("nerdctl volume create %s", name))
	if err != nil && !strings.Contains(err.Error(), "already exists") {
		return err
	}
	return nil
}

func (m *Manager) GetContainerIP(containerID string) (string, error) {
	out, err := m.wsl.Run(fmt.Sprintf("nerdctl inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' %s", containerID))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (m *Manager) GetStats(containerID string) (string, error) {
	out, err := m.wsl.Run(fmt.Sprintf("nerdctl stats --no-stream %s", containerID))
	if err != nil {
		return "", err
	}
	return out, nil
}

// StreamLogs returns the last `tail` lines of container logs for SSE streaming.
// Each call fetches the current log output; the caller diffs with previous output.
func (m *Manager) StreamLogs(containerID string, tail int) (string, error) {
	cmd := fmt.Sprintf("nerdctl logs --tail %d %s 2>&1", tail, containerID)
	out, err := m.wsl.Run(cmd)
	if err != nil {
		return "", err
	}
	return out, nil
}