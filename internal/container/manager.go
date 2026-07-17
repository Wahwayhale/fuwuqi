package container

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/homeserv/homeserv/internal/wsl"
)

type Manager struct {
	wsl *wsl.Manager
}

func NewManager(w *wsl.Manager) *Manager {
	return &Manager{wsl: w}
}

type CreateOpts struct {
	Name              string
	Image             string
	Port              int
	HostPort          int
	PublishRandomPort bool
	MemoryMB          int
	DiskGB            int
	CPULimit          float64
	EnvVars           map[string]string
	Labels            map[string]string
	Volumes           map[string]string
	Network           string
	Command           []string
	WorkDir           string
}

func (m *Manager) Build(contextPath, dockerfilePath, tag string) (string, error) {
	return m.BuildContext(context.Background(), contextPath, dockerfilePath, tag)
}

func (m *Manager) BuildContext(ctx context.Context, contextPath, dockerfilePath, tag string) (string, error) {
	args := []string{"build", "-t", tag}
	if dockerfilePath != "" {
		args = append(args, "-f", dockerfilePath)
	}
	args = append(args, contextPath)

	out, err := m.wsl.RunArgsContextWithTimeout(ctx, 5*time.Minute, "nerdctl", args...)
	if err != nil {
		return "", fmt.Errorf("build image: %w\n%s", err, out)
	}
	return tag, nil
}

func (m *Manager) Create(opts CreateOpts) (string, error) {
	return m.CreateContext(context.Background(), opts)
}

func (m *Manager) CreateContext(ctx context.Context, opts CreateOpts) (string, error) {
	args, err := buildCreateArgs(opts)
	if err != nil {
		return "", err
	}

	out, err := m.wsl.RunArgsContext(ctx, "nerdctl", args...)
	if err != nil {
		return "", fmt.Errorf("create container: %w\n%s", err, out)
	}

	containerID := strings.TrimSpace(out)
	if len(containerID) > 12 {
		containerID = containerID[:12]
	}
	return containerID, nil
}

func buildCreateArgs(opts CreateOpts) ([]string, error) {
	args := []string{"run", "-d"}

	args = append(args, "--name", opts.Name)

	if opts.MemoryMB > 0 {
		args = append(args, fmt.Sprintf("--memory=%dm", opts.MemoryMB))
	}

	if opts.CPULimit > 0 {
		args = append(args, fmt.Sprintf("--cpus=%.1f", opts.CPULimit))
	}

	if opts.Network != "" {
		args = append(args, "--network", opts.Network)
	} else {
		args = append(args, "--network", "homeserv_internal")
	}

	if opts.PublishRandomPort && opts.HostPort > 0 {
		return nil, fmt.Errorf("host port and random port publishing are mutually exclusive")
	}
	if (opts.PublishRandomPort || opts.HostPort > 0) && opts.Port <= 0 {
		return nil, fmt.Errorf("container port must be positive when publishing a port")
	}
	if opts.Port > 0 {
		publishedPort := fmt.Sprintf("%d:%d", opts.Port, opts.Port)
		if opts.PublishRandomPort {
			publishedPort = fmt.Sprintf("127.0.0.1::%d", opts.Port)
		} else if opts.HostPort > 0 {
			publishedPort = fmt.Sprintf("%d:%d", opts.HostPort, opts.Port)
		}
		args = append(args, "-p", publishedPort)
	}

	labelKeys := make([]string, 0, len(opts.Labels))
	for k := range opts.Labels {
		labelKeys = append(labelKeys, k)
	}
	sort.Strings(labelKeys)
	for _, k := range labelKeys {
		args = append(args, "--label", k+"="+opts.Labels[k])
	}

	envKeys := make([]string, 0, len(opts.EnvVars))
	for k := range opts.EnvVars {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)
	for _, k := range envKeys {
		args = append(args, "-e", k+"="+opts.EnvVars[k])
	}

	volumeSources := make([]string, 0, len(opts.Volumes))
	for src := range opts.Volumes {
		volumeSources = append(volumeSources, src)
	}
	sort.Strings(volumeSources)
	for _, src := range volumeSources {
		args = append(args, "-v", src+":"+opts.Volumes[src])
	}

	if opts.WorkDir != "" {
		args = append(args, "-w", opts.WorkDir)
	}

	args = append(args, opts.Image)

	if len(opts.Command) > 0 {
		args = append(args, opts.Command...)
	}

	return args, nil
}

func (m *Manager) Start(containerID string) error {
	_, err := m.wsl.RunArgs("nerdctl", "start", containerID)
	return err
}

func (m *Manager) Stop(containerID string) error {
	_, err := m.wsl.RunArgs("nerdctl", "stop", containerID)
	return err
}

func (m *Manager) Restart(containerID string) error {
	_, err := m.wsl.RunArgs("nerdctl", "restart", containerID)
	return err
}

func (m *Manager) UpdateResources(containerID string, memoryMB int, cpuLimit float64) error {
	args, err := buildUpdateResourcesArgs(containerID, memoryMB, cpuLimit)
	if err != nil {
		return err
	}
	_, err = m.wsl.RunArgs("nerdctl", args...)
	if err != nil {
		return fmt.Errorf("update container resources: %w", err)
	}
	return nil
}

func buildUpdateResourcesArgs(containerID string, memoryMB int, cpuLimit float64) ([]string, error) {
	containerID = strings.TrimSpace(containerID)
	if containerID == "" {
		return nil, fmt.Errorf("container ID is required")
	}
	if memoryMB <= 0 || cpuLimit <= 0 {
		return nil, fmt.Errorf("memory and CPU limits must be positive")
	}
	return []string{
		"update",
		fmt.Sprintf("--memory=%dm", memoryMB),
		"--cpus=" + strconv.FormatFloat(cpuLimit, 'f', -1, 64),
		containerID,
	}, nil
}

func (m *Manager) Remove(containerID string) error {
	return m.RemoveContext(context.Background(), containerID)
}

func (m *Manager) RemoveContext(ctx context.Context, containerID string) error {
	_, err := m.wsl.RunArgsContext(ctx, "nerdctl", "rm", "-f", containerID)
	return err
}

func (m *Manager) Logs(containerID string, tail int) (string, error) {
	args := []string{"logs"}
	if tail > 0 {
		args = append(args, "--tail", fmt.Sprintf("%d", tail))
	}
	args = append(args, containerID)
	out, err := m.wsl.RunArgs("nerdctl", args...)
	if err != nil {
		return "", err
	}
	return out, nil
}

func (m *Manager) Inspect(containerID string) (string, error) {
	out, err := m.wsl.RunArgs("nerdctl", "inspect", containerID)
	if err != nil {
		return "", err
	}
	return out, nil
}

func (m *Manager) IsRunning(containerID string) bool {
	running, err := m.IsRunningContext(context.Background(), containerID)
	return err == nil && running
}

func (m *Manager) IsRunningContext(ctx context.Context, containerID string) (bool, error) {
	out, err := m.wsl.RunArgsContext(
		ctx,
		"nerdctl",
		"inspect",
		"--format",
		"{{.State.Running}}",
		containerID,
	)
	if err != nil {
		return false, fmt.Errorf("inspect container state: %w", err)
	}
	return parseRunningContainerOutput(out)
}

func parseRunningContainerOutput(out string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(out)) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("unexpected container running state %q", strings.TrimSpace(out))
	}
}

func (m *Manager) GetPublishedPortContext(ctx context.Context, containerID string, containerPort int) (int, error) {
	if strings.TrimSpace(containerID) == "" {
		return 0, fmt.Errorf("container ID is required")
	}
	if containerPort <= 0 || containerPort > 65535 {
		return 0, fmt.Errorf("container port must be between 1 and 65535")
	}

	out, err := m.wsl.RunArgsContext(
		ctx,
		"nerdctl",
		"port",
		containerID,
		fmt.Sprintf("%d/tcp", containerPort),
	)
	if err != nil {
		return 0, fmt.Errorf("get published port: %w", err)
	}
	return parsePublishedPort(out)
}

func parsePublishedPort(out string) (int, error) {
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if index := strings.LastIndex(line, "->"); index >= 0 {
			line = strings.TrimSpace(line[index+2:])
		}

		portText := line
		if _, port, err := net.SplitHostPort(line); err == nil {
			portText = port
		} else if index := strings.LastIndex(line, ":"); index >= 0 {
			portText = line[index+1:]
		}

		port, err := strconv.Atoi(strings.TrimSpace(portText))
		if err == nil && port > 0 && port <= 65535 {
			return port, nil
		}
	}
	return 0, fmt.Errorf("published port not found in %q", strings.TrimSpace(out))
}

func (m *Manager) GetImageContext(ctx context.Context, containerID string) (string, error) {
	out, err := m.wsl.RunArgsContext(
		ctx,
		"nerdctl",
		"inspect",
		"--format",
		"{{.Image}}",
		containerID,
	)
	if err != nil {
		return "", fmt.Errorf("get container image: %w", err)
	}
	return parseContainerImage(out)
}

func parseContainerImage(out string) (string, error) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if image := strings.TrimSpace(lines[i]); image != "" {
			return image, nil
		}
	}
	return "", fmt.Errorf("container image is empty")
}

func (m *Manager) ImageExistsContext(ctx context.Context, image string) (bool, error) {
	out, err := m.wsl.RunArgsContext(
		ctx,
		"nerdctl",
		"image",
		"inspect",
		"--format",
		"{{.ID}}",
		image,
	)
	if err != nil {
		if isMissingImageMessage(out + "\n" + err.Error()) {
			return false, nil
		}
		return false, fmt.Errorf("inspect image: %w", err)
	}
	return parseImageExists(out)
}

func parseImageExists(out string) (bool, error) {
	if strings.TrimSpace(out) == "" {
		return false, fmt.Errorf("image inspect returned an empty ID")
	}
	return true, nil
}

func isMissingImageMessage(message string) bool {
	message = strings.ToLower(message)
	return strings.Contains(message, "no such image") ||
		strings.Contains(message, "image does not exist") ||
		strings.Contains(message, "not found")
}

func (m *Manager) RemoveImageContext(ctx context.Context, image string) error {
	_, err := m.wsl.RunArgsContext(ctx, "nerdctl", "image", "rm", image)
	if err != nil {
		return fmt.Errorf("remove image: %w", err)
	}
	return nil
}

func (m *Manager) TagImageContext(ctx context.Context, source, target string) error {
	args, err := buildTagImageArgs(source, target)
	if err != nil {
		return err
	}

	out, err := m.wsl.RunArgsContext(ctx, "nerdctl", args...)
	if err != nil {
		return fmt.Errorf("tag image %q as %q: %w\n%s", args[2], args[3], err, out)
	}
	return nil
}

func buildTagImageArgs(source, target string) ([]string, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return nil, fmt.Errorf("source image is required")
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, fmt.Errorf("target image is required")
	}

	return []string{"image", "tag", source, target}, nil
}

func (m *Manager) List() ([]string, error) {
	out, err := m.wsl.RunArgs("nerdctl", "ps", "-a", "--format", "{{.ID}}")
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
	_, err := m.wsl.RunArgsWithTimeout(5*time.Minute, "nerdctl", "pull", image)
	return err
}

func (m *Manager) CreateNetwork(name string) error {
	_, err := m.wsl.RunArgs("nerdctl", "network", "create", name)
	if err != nil && !strings.Contains(err.Error(), "already exists") {
		return err
	}
	return nil
}

func (m *Manager) CreateVolume(name string) error {
	_, err := m.wsl.RunArgs("nerdctl", "volume", "create", name)
	if err != nil && !strings.Contains(err.Error(), "already exists") {
		return err
	}
	return nil
}

func (m *Manager) GetContainerIP(containerID string) (string, error) {
	out, err := m.wsl.RunArgs("nerdctl", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", containerID)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (m *Manager) GetStats(containerID string) (string, error) {
	out, err := m.wsl.RunArgs("nerdctl", "stats", "--no-stream", containerID)
	if err != nil {
		return "", err
	}
	return out, nil
}

// StreamLogs returns the last `tail` lines of container logs for SSE streaming.
// Each call fetches the current log output; the caller diffs with previous output.
func (m *Manager) StreamLogs(containerID string, tail int) (string, error) {
	out, err := m.wsl.RunArgsWithTimeout(10*time.Second, "nerdctl", "logs", "--tail", fmt.Sprintf("%d", tail), containerID)
	if err != nil {
		return "", err
	}
	return out, nil
}
