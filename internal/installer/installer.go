package installer

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/homeserv/homeserv/internal/wsl"
)

const (
	alpineRootfsURL    = "https://dl-cdn.alpinelinux.org/alpine/v3.21/releases/x86_64/alpine-minirootfs-3.21.3-x86_64.tar.gz"
	containerdVersion  = "1.7.27"
	nerdctlVersion     = "2.0.4"
	traefikVersion     = "v3.4.0"
	cloudflaredVersion = "2026.6.1"
)

// Pinned SHA256 checksums for every downloaded artifact (versions above are
// pinned, so the hashes are stable). nerdctl/traefik values come from the
// upstream release checksum files; the Alpine value from the official .sha256
// sidecar; cloudflared publishes no checksum, so the value is pinned from a
// verified download of the 2026.6.1 release.
const (
	alpineRootfsSHA256 = "1a694899e406ce55d32334c47ac0b2efb6c06d7e878102d1840892ad44cd5239"
	nerdctlSHA256      = "2f9d22179868db4f0a1daf2fd65f58a24f8a78efd2d9b17659f56bcdce85efd0"
	traefikSHA256      = "78ceb01a940966c88ab6818d33655e89a50cb7626485c02e28662f79f27f77df"
	cloudflaredSHA256  = "5861a10a438fe8ddcfebb3b830f83966cbf193edafce0fe2eeb198fbae1f7a22"
)

// ProgressEntry represents a single installation progress log entry.
type ProgressEntry struct {
	Time    time.Time `json:"time"`
	Step    string    `json:"step"`
	Message string    `json:"message"`
	Level   string    `json:"level"` // info, warn, error, success
}

// ComponentStatus represents the status of a single component.
type ComponentStatus struct {
	Name           string `json:"name"`
	Label          string `json:"label"`
	Required       bool   `json:"required"`
	Installed      bool   `json:"installed"`
	Version        string `json:"version,omitempty"`
	CanAutoInstall bool   `json:"can_auto_install"`
	Detail         string `json:"detail,omitempty"`
}

// FullCheckResult holds the result of checking all components.
type FullCheckResult struct {
	Components []ComponentStatus `json:"components"`
	AllReady   bool              `json:"all_ready"`
}

// InstallState represents the current installation state.
type InstallState struct {
	Status   string          `json:"status"` // idle, installing, done, error
	Progress []ProgressEntry `json:"progress"`
}

type Installer struct {
	wsl      *wsl.Manager
	dataDir  string
	mu       sync.Mutex
	progress []ProgressEntry
	state    string // idle, installing, done, error
}

func NewInstaller(w *wsl.Manager, dataDir string) *Installer {
	return &Installer{
		wsl:     w,
		dataDir: dataDir,
		state:   "idle",
	}
}

// GetState returns the current installation state (thread-safe).
func (inst *Installer) GetState() string {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	return inst.state
}

// SetError sets the installation state to error.
func (inst *Installer) SetError(msg string) {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	inst.state = "error"
	inst.progress = append(inst.progress, ProgressEntry{
		Time:    time.Now(),
		Step:    "error",
		Message: msg,
		Level:   "error",
	})
}

// GetProgress returns all progress entries (thread-safe).
func (inst *Installer) GetProgress() []ProgressEntry {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	result := make([]ProgressEntry, len(inst.progress))
	copy(result, inst.progress)
	return result
}

func (inst *Installer) addProgress(step, message, level string) {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	inst.progress = append(inst.progress, ProgressEntry{
		Time:    time.Now(),
		Step:    step,
		Message: message,
		Level:   level,
	})
}

// CheckAllComponents checks all required components and returns their status.
func (inst *Installer) CheckAllComponents() *FullCheckResult {
	result := &FullCheckResult{}

	// 1. WSL2 feature
	wslFeature := inst.checkWSL2Feature()
	result.Components = append(result.Components, wslFeature)

	// 2. WSL2 distro
	wslDist := inst.checkWSLDistro()
	result.Components = append(result.Components, wslDist)

	// 3. WebView2 Runtime (only on Windows)
	if runtime.GOOS == "windows" {
		webview2 := inst.checkWebView2()
		result.Components = append(result.Components, webview2)
	}

	// 4. Containerd (inside WSL)
	containerd := inst.checkContainerd()
	result.Components = append(result.Components, containerd)

	// 5. Nerdctl (inside WSL)
	nerdctl := inst.checkNerdctl()
	result.Components = append(result.Components, nerdctl)

	// 6. Traefik (inside WSL)
	traefik := inst.checkTraefik()
	result.Components = append(result.Components, traefik)

	// 7. Cloudflared (inside WSL)
	cloudflared := inst.checkCloudflared()
	result.Components = append(result.Components, cloudflared)

	for _, c := range result.Components {
		if c.Required && !c.Installed {
			result.AllReady = false
			return result
		}
	}
	result.AllReady = true
	return result
}

func (inst *Installer) checkWSL2Feature() ComponentStatus {
	cs := ComponentStatus{
		Name:           "wsl2_feature",
		Label:          "WSL2 功能",
		Required:       true,
		CanAutoInstall: true,
	}

	// Check if wsl.exe exists
	wslExe, err := exec.LookPath("wsl.exe")
	if err != nil {
		cs.Detail = "wsl.exe 未找到，需要启用 WSL2 功能"
		return cs
	}
	_ = wslExe

	cmd := exec.Command("wsl.exe", "--status")
	cmd.SysProcAttr = execProcAttr()
	out, err := cmd.CombinedOutput()
	if err != nil {
		cs.Detail = "WSL2 功能未启用或未正确安装"
		return cs
	}

	output := string(out)
	if strings.Contains(output, "默认版本") || strings.Contains(output, "Default Version") || strings.Contains(strings.ToLower(output), "version: 2") {
		cs.Installed = true
		// Extract version
		if strings.Contains(output, "2") {
			cs.Version = "WSL2"
		}
		cs.Detail = "WSL2 已启用"
	} else {
		// Try wsl --list --verbose to check default version
		cmd2 := exec.Command("wsl.exe", "-l", "-v")
		cmd2.SysProcAttr = execProcAttr()
		out2, _ := cmd2.CombinedOutput()
		if strings.Contains(string(out2), "VERSION") && strings.Contains(string(out2), "2") {
			cs.Installed = true
			cs.Version = "WSL2"
			cs.Detail = "WSL2 已启用"
		} else {
			cs.Detail = "WSL2 功能可能未正确配置"
		}
	}
	return cs
}

func (inst *Installer) checkWSLDistro() ComponentStatus {
	cs := ComponentStatus{
		Name:           "wsl_distro",
		Label:          "HomeServ Linux 实例",
		Required:       true,
		CanAutoInstall: true,
	}
	if !inst.wsl.IsAvailable() {
		cs.Detail = "WSL2 未就绪"
		return cs
	}
	if inst.wsl.DistExists() {
		cs.Installed = true
		cs.Detail = "HomeServ 实例已存在"
	} else {
		cs.Detail = "需要创建 HomeServ Linux 实例"
	}
	return cs
}

func (inst *Installer) checkWebView2() ComponentStatus {
	cs := ComponentStatus{
		Name:           "webview2",
		Label:          "WebView2 Runtime",
		Required:       true,
		CanAutoInstall: false,
	}
	// Check registry for WebView2 Runtime
	registryPaths := []string{
		`SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`,
		`SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`,
	}
	for _, regPath := range registryPaths {
		if checkRegistryKey(regPath) {
			cs.Installed = true
			cs.Version = getRegistryValue(regPath, "pv")
			cs.Detail = "WebView2 Runtime 已安装"
			return cs
		}
	}
	cs.Detail = "WebView2 Runtime 未安装，请从 Microsoft 官网下载安装"
	return cs
}

func (inst *Installer) checkContainerd() ComponentStatus {
	cs := ComponentStatus{
		Name:           "containerd",
		Label:          "Containerd 容器运行时",
		Required:       true,
		CanAutoInstall: true,
	}
	if !inst.wsl.IsAvailable() || !inst.wsl.DistExists() {
		cs.Detail = "依赖 WSL2 实例"
		return cs
	}
	out, err := inst.wsl.RunWithTimeout(10*time.Second, "which containerd 2>/dev/null && containerd --version 2>/dev/null")
	if err != nil || strings.TrimSpace(out) == "" {
		cs.Detail = "未安装"
		return cs
	}
	cs.Installed = true
	cs.Version = strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
	cs.Detail = "Containerd 已安装"
	return cs
}

func (inst *Installer) checkNerdctl() ComponentStatus {
	cs := ComponentStatus{
		Name:           "nerdctl",
		Label:          "Nerdctl 容器管理工具",
		Required:       true,
		CanAutoInstall: true,
	}
	if !inst.wsl.IsAvailable() || !inst.wsl.DistExists() {
		cs.Detail = "依赖 WSL2 实例"
		return cs
	}
	out, err := inst.wsl.RunWithTimeout(10*time.Second, "which nerdctl 2>/dev/null && nerdctl --version 2>/dev/null")
	if err != nil || strings.TrimSpace(out) == "" {
		cs.Detail = "未安装"
		return cs
	}
	cs.Installed = true
	cs.Version = strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
	cs.Detail = "Nerdctl 已安装"
	return cs
}

func (inst *Installer) checkTraefik() ComponentStatus {
	cs := ComponentStatus{
		Name:           "traefik",
		Label:          "Traefik 反向代理",
		Required:       true,
		CanAutoInstall: true,
	}
	if !inst.wsl.IsAvailable() || !inst.wsl.DistExists() {
		cs.Detail = "依赖 WSL2 实例"
		return cs
	}
	out, err := inst.wsl.RunWithTimeout(10*time.Second, "which traefik 2>/dev/null && traefik version 2>/dev/null | head -1")
	if err != nil || strings.TrimSpace(out) == "" {
		cs.Detail = "未安装"
		return cs
	}
	cs.Installed = true
	cs.Version = strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
	cs.Detail = "Traefik 已安装"
	return cs
}

func (inst *Installer) checkCloudflared() ComponentStatus {
	cs := ComponentStatus{
		Name:           "cloudflared",
		Label:          "Cloudflared 隧道工具",
		Required:       false,
		CanAutoInstall: true,
	}
	if !inst.wsl.IsAvailable() || !inst.wsl.DistExists() {
		cs.Detail = "依赖 WSL2 实例"
		return cs
	}
	out, err := inst.wsl.RunWithTimeout(10*time.Second, "which cloudflared 2>/dev/null && cloudflared --version 2>/dev/null")
	if err != nil || strings.TrimSpace(out) == "" {
		cs.Detail = "未安装（可选，用于内网穿透）"
		return cs
	}
	cs.Installed = true
	cs.Version = strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
	cs.Detail = "Cloudflared 已安装"
	return cs
}

// InstallWSL2 enables WSL2 feature on Windows using dism.exe
func (inst *Installer) InstallWSL2() error {
	inst.addProgress("wsl2", "正在启用 WSL2 功能...", "info")

	// Enable WSL feature
	cmd := exec.Command("dism.exe", "/online", "/enable-feature", "/featurename:Microsoft-Windows-Subsystem-Linux", "/all", "/norestart")
	cmd.SysProcAttr = execProcAttr()
	out, err := cmd.CombinedOutput()
	if err != nil {
		// Check if already enabled
		if !strings.Contains(string(out), "已启用") && !strings.Contains(string(out), "already") {
			inst.addProgress("wsl2", fmt.Sprintf("启用 WSL 功能失败: %s", string(out)), "error")
			return fmt.Errorf("enable WSL feature: %w\n%s", err, string(out))
		}
	}
	inst.addProgress("wsl2", "WSL 功能已启用", "success")

	// Enable Virtual Machine Platform
	cmd = exec.Command("dism.exe", "/online", "/enable-feature", "/featurename:VirtualMachinePlatform", "/all", "/norestart")
	cmd.SysProcAttr = execProcAttr()
	out, err = cmd.CombinedOutput()
	if err != nil {
		if !strings.Contains(string(out), "已启用") && !strings.Contains(string(out), "already") {
			inst.addProgress("wsl2", fmt.Sprintf("启用虚拟机平台失败: %s", string(out)), "warn")
		}
	}
	inst.addProgress("wsl2", "虚拟机平台已启用", "success")

	// Set WSL2 as default version
	cmd = exec.Command("wsl.exe", "--set-default-version", "2")
	cmd.SysProcAttr = execProcAttr()
	cmd.Run()
	inst.addProgress("wsl2", "WSL2 已设为默认版本", "success")

	return nil
}

// InstallAll installs all required components step by step.
func (inst *Installer) InstallAll() error {
	// Reset progress and set state
	inst.mu.Lock()
	inst.progress = nil
	inst.state = "installing"
	inst.mu.Unlock()

	// Set done/error state on return
	defer func() {
		inst.mu.Lock()
		if inst.state == "installing" {
			inst.state = "done"
		}
		inst.mu.Unlock()
	}()

	// Step 1: Check/Enable WSL2 feature
	inst.addProgress("wsl2", "检测 WSL2 功能...", "info")
	if !inst.wsl.IsAvailable() {
		if err := inst.InstallWSL2(); err != nil {
			return err
		}
	} else {
		inst.addProgress("wsl2", "WSL2 功能已就绪", "success")
	}

	// Step 2: Create WSL2 distro
	inst.addProgress("distro", "检查 HomeServ Linux 实例...", "info")
	if !inst.wsl.DistExists() {
		if err := inst.createDistro(); err != nil {
			return err
		}
	} else {
		inst.addProgress("distro", "HomeServ 实例已存在", "success")
	}

	// Step 3: Configure Linux
	inst.addProgress("config", "配置 Linux 环境...", "info")
	if err := inst.configureLinux(); err != nil {
		inst.addProgress("config", fmt.Sprintf("配置失败: %v", err), "error")
		return fmt.Errorf("configure linux: %w", err)
	}
	inst.addProgress("config", "Linux 环境配置完成", "success")

	// Step 4: Install Containerd + Nerdctl
	inst.addProgress("containerd", "安装 Containerd 和 Nerdctl...", "info")
	if err := inst.installContainerd(); err != nil {
		inst.addProgress("containerd", fmt.Sprintf("安装失败: %v", err), "error")
		return fmt.Errorf("install containerd: %w", err)
	}
	inst.addProgress("containerd", "Containerd 和 Nerdctl 安装完成", "success")

	// Step 5: Install Traefik
	inst.addProgress("traefik", "安装 Traefik...", "info")
	if err := inst.installTraefik(); err != nil {
		inst.addProgress("traefik", fmt.Sprintf("安装失败: %v", err), "error")
		return fmt.Errorf("install traefik: %w", err)
	}
	inst.addProgress("traefik", "Traefik 安装完成", "success")

	// Step 6: Install Cloudflared
	inst.addProgress("cloudflared", "安装 Cloudflared...", "info")
	if err := inst.installCloudflared(); err != nil {
		inst.addProgress("cloudflared", fmt.Sprintf("安装失败: %v", err), "warn")
		// Cloudflared is optional, don't fail
	} else {
		inst.addProgress("cloudflared", "Cloudflared 安装完成", "success")
	}

	// Step 7: Start services
	inst.addProgress("services", "启动后台服务...", "info")
	if err := inst.startServices(); err != nil {
		inst.addProgress("services", fmt.Sprintf("启动服务警告: %v", err), "warn")
	} else {
		inst.addProgress("services", "后台服务已启动", "success")
	}

	inst.addProgress("done", "所有组件安装完成！", "success")
	return nil
}

func (inst *Installer) createDistro() error {
	inst.addProgress("distro", "下载 Alpine Linux rootfs...", "info")
	cacheDir := filepath.Join(inst.dataDir, "cache")
	os.MkdirAll(cacheDir, 0755)

	rootfsPath := filepath.Join(cacheDir, "alpine-rootfs.tar.gz")
	if _, err := os.Stat(rootfsPath); os.IsNotExist(err) {
		if err := inst.downloadFile(alpineRootfsURL, rootfsPath); err != nil {
			return fmt.Errorf("download rootfs: %w", err)
		}
		inst.addProgress("distro", "rootfs 下载完成", "success")
	} else {
		inst.addProgress("distro", "使用已缓存的 rootfs", "info")
	}
	if err := verifyFileSHA256(rootfsPath, alpineRootfsSHA256); err != nil {
		// A corrupt or tampered cache must not be imported; drop it.
		os.Remove(rootfsPath)
		return fmt.Errorf("verify rootfs: %w", err)
	}

	inst.addProgress("distro", "创建 HomeServ WSL2 实例...", "info")
	instDir := filepath.Join(inst.dataDir, "wsl")
	os.MkdirAll(instDir, 0755)

	if err := inst.wsl.Import(instDir, rootfsPath); err != nil {
		return fmt.Errorf("import WSL2 dist: %w", err)
	}
	inst.addProgress("distro", "HomeServ 实例创建成功", "success")
	return nil
}

func (inst *Installer) downloadFile(url, dest string) error {
	resp, err := http.Get(url)
	if err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: status %d", url, resp.StatusCode)
	}

	f, err := os.Create(dest)
	if err != nil {
		return fmt.Errorf("create %s: %w", dest, err)
	}
	defer f.Close()

	_, err = io.Copy(f, resp.Body)
	return err
}

// verifyFileSHA256 checks that the file at path matches the expected hex-encoded
// SHA256 digest.
func verifyFileSHA256(path, wantHex string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("hash %s: %w", path, err)
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != strings.ToLower(strings.TrimSpace(wantHex)) {
		return fmt.Errorf("SHA256 mismatch for %s: got %s, want %s", filepath.Base(path), got, wantHex)
	}
	return nil
}

func (inst *Installer) configureLinux() error {
	script := `
set -e
apk update
apk add --no-cache ca-certificates curl git openssh-client
mkdir -p /var/lib/homeserv/projects
mkdir -p /var/lib/homeserv/volumes
mkdir -p /var/lib/homeserv/traefik/dynamic
mkdir -p /var/lib/homeserv/backups
mkdir -p /var/lib/homeserv/tunnels
mkdir -p /etc/homeserv
`
	_, err := inst.wsl.Run(script)
	return err
}

func (inst *Installer) installContainerd() error {
	script := fmt.Sprintf(`
set -e
# Check if already installed
if command -v containerd &>/dev/null && command -v nerdctl &>/dev/null; then
  echo "Already installed, skipping"
  exit 0
fi

apk add --no-cache containerd
rc-update add containerd default 2>/dev/null || true
rc-service containerd start 2>/dev/null || containerd &

# Install nerdctl
curl -sSL https://github.com/containerd/nerdctl/releases/download/v%s/nerdctl-%s-linux-amd64.tar.gz -o /tmp/nerdctl.tar.gz
echo "%s  /tmp/nerdctl.tar.gz" | sha256sum -c -
tar xzf /tmp/nerdctl.tar.gz -C /usr/local/bin nerdctl
rm /tmp/nerdctl.tar.gz

# Create homeserv network
nerdctl network create homeserv_internal 2>/dev/null || true
`, nerdctlVersion, nerdctlVersion, nerdctlSHA256)

	_, err := inst.wsl.Run(script)
	return err
}

func (inst *Installer) installTraefik() error {
	script := fmt.Sprintf(`
set -e
if command -v traefik &>/dev/null; then
  echo "Traefik already installed"
  exit 0
fi

curl -sSL https://github.com/traefik/traefik/releases/download/%s/traefik_%s_linux_amd64.tar.gz -o /tmp/traefik.tar.gz
echo "%s  /tmp/traefik.tar.gz" | sha256sum -c -
tar xzf /tmp/traefik.tar.gz -C /usr/local/bin traefik
rm /tmp/traefik.tar.gz
chmod +x /usr/local/bin/traefik

cat > /etc/homeserv/traefik.yml << 'TRAEFIK_CONF'
api:
  dashboard: false
providers:
  file:
    directory: /var/lib/homeserv/traefik/dynamic
    watch: true
entryPoints:
  web:
    address: ":80"
  websecure:
    address: ":443"
certificatesResolvers:
  letsencrypt:
    acme:
      email: homeserv@localhost
      storage: /var/lib/homeserv/traefik/acme.json
      tlsChallenge: {}
TRAEFIK_CONF

touch /var/lib/homeserv/traefik/acme.json
chmod 600 /var/lib/homeserv/traefik/acme.json
`, traefikVersion, traefikVersion[1:], traefikSHA256)

	_, err := inst.wsl.Run(script)
	return err
}

func (inst *Installer) installCloudflared() error {
	script := fmt.Sprintf(`
set -e
if command -v cloudflared &>/dev/null; then
  echo "Cloudflared already installed"
  exit 0
fi

curl -sSL https://github.com/cloudflare/cloudflared/releases/download/%s/cloudflared-linux-amd64 -o /tmp/cloudflared
echo "%s  /tmp/cloudflared" | sha256sum -c -
mv /tmp/cloudflared /usr/local/bin/cloudflared
chmod +x /usr/local/bin/cloudflared
`, cloudflaredVersion, cloudflaredSHA256)

	_, err := inst.wsl.Run(script)
	return err
}

func (inst *Installer) startServices() error {
	script := `
rc-service containerd start 2>/dev/null || containerd &
sleep 2
traefik --configFile=/etc/homeserv/traefik.yml &
`
	_, err := inst.wsl.Run(script)
	return err
}

// CheckRuntimeStatus checks the old-style runtime status (for backwards compat).
func (inst *Installer) CheckRuntimeStatus() (wsl2Installed, containerdReady, traefikReady bool) {
	result := inst.CheckAllComponents()
	for _, c := range result.Components {
		switch c.Name {
		case "wsl_distro":
			wsl2Installed = c.Installed
		case "containerd":
			containerdReady = c.Installed
		case "traefik":
			traefikReady = c.Installed
		}
	}
	return
}
