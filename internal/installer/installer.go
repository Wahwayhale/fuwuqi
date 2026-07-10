package installer

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/homeserv/homeserv/internal/wsl"
)

const (
	alpineRootfsURL    = "https://dl-cdn.alpinelinux.org/alpine/v3.21/releases/x86_64/alpine-minirootfs-3.21.3-x86_64.tar.gz"
	containerdVersion  = "1.7.27"
	nerdctlVersion     = "2.0.4"
	traefikVersion     = "v3.4.0"
	cloudflaredVersion = "2026.6.1"
)

type ProgressCallback func(step string, current, total int64)

type Installer struct {
	wsl      *wsl.Manager
	dataDir  string
	onProgress ProgressCallback
}

func NewInstaller(w *wsl.Manager, dataDir string) *Installer {
	return &Installer{
		wsl:     w,
		dataDir: dataDir,
	}
}

func (inst *Installer) SetProgressCallback(cb ProgressCallback) {
	inst.onProgress = cb
}

func (inst *Installer) progress(step string, current, total int64) {
	if inst.onProgress != nil {
		inst.onProgress(step, current, total)
	}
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

	_, err = io.Copy(f, &progressReader{
		r:        resp.Body,
		total:    resp.ContentLength,
		onUpdate: func(n int64) { inst.progress(filepath.Base(url), n, resp.ContentLength) },
	})
	return err
}

type progressReader struct {
	r        io.Reader
	total    int64
	read     int64
	onUpdate func(int64)
}

func (pr *progressReader) Read(p []byte) (int, error) {
	n, err := pr.r.Read(p)
	pr.read += int64(n)
	if pr.onUpdate != nil {
		pr.onUpdate(pr.read)
	}
	return n, err
}

func (inst *Installer) InstallAll() error {
	cacheDir := filepath.Join(inst.dataDir, "cache")
	os.MkdirAll(cacheDir, 0755)

	instDir := filepath.Join(inst.dataDir, "wsl")
	os.MkdirAll(instDir, 0755)

	if !inst.wsl.IsAvailable() {
		return fmt.Errorf("WSL2 is not available. Please enable WSL2 first")
	}

	if inst.wsl.DistExists() {
		inst.progress("checking_runtime", 100, 100)
		return nil
	}

	inst.progress("downloading_rootfs", 0, 1)
	rootfsPath := filepath.Join(cacheDir, "alpine-rootfs.tar.gz")
	if _, err := os.Stat(rootfsPath); os.IsNotExist(err) {
		if err := inst.downloadFile(alpineRootfsURL, rootfsPath); err != nil {
			return fmt.Errorf("download rootfs: %w", err)
		}
	}

	inst.progress("importing_wsl2", 0, 1)
	if err := inst.wsl.Import(instDir, rootfsPath); err != nil {
		return fmt.Errorf("import WSL2 dist: %w", err)
	}

	inst.progress("configuring_linux", 0, 1)
	if err := inst.configureLinux(); err != nil {
		return fmt.Errorf("configure linux: %w", err)
	}

	inst.progress("installing_containerd", 0, 1)
	if err := inst.installContainerd(cacheDir); err != nil {
		return fmt.Errorf("install containerd: %w", err)
	}

	inst.progress("installing_traefik", 0, 1)
	if err := inst.installTraefik(cacheDir); err != nil {
		return fmt.Errorf("install traefik: %w", err)
	}

	inst.progress("installing_cloudflared", 0, 1)
	if err := inst.installCloudflared(cacheDir); err != nil {
		return fmt.Errorf("install cloudflared: %w", err)
	}

	inst.progress("starting_services", 0, 1)
	if err := inst.startServices(); err != nil {
		return fmt.Errorf("start services: %w", err)
	}

	inst.progress("complete", 100, 100)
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

func (inst *Installer) installContainerd(cacheDir string) error {
	script := fmt.Sprintf(`
set -e
apk add --no-cache containerd
rc-update add containerd default
rc-service containerd start

# Install nerdctl
curl -sSL https://github.com/containerd/nerdctl/releases/download/v%s/nerdctl-%s-linux-amd64.tar.gz -o /tmp/nerdctl.tar.gz
tar xzf /tmp/nerdctl.tar.gz -C /usr/local/bin nerdctl
rm /tmp/nerdctl.tar.gz

# Create homeserv network
nerdctl network create homeserv_internal 2>/dev/null || true
`, nerdctlVersion, nerdctlVersion)

	_, err := inst.wsl.Run(script)
	return err
}

func (inst *Installer) installTraefik(cacheDir string) error {
	script := fmt.Sprintf(`
set -e
curl -sSL https://github.com/traefik/traefik/releases/download/%s/traefik_%s_linux_amd64.tar.gz -o /tmp/traefik.tar.gz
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
`, traefikVersion, traefikVersion[1:])

	_, err := inst.wsl.Run(script)
	return err
}

func (inst *Installer) installCloudflared(cacheDir string) error {
	script := fmt.Sprintf(`
set -e
curl -sSL https://github.com/cloudflare/cloudflared/releases/download/%s/cloudflared-linux-amd64 -o /usr/local/bin/cloudflared
chmod +x /usr/local/bin/cloudflared
`, cloudflaredVersion)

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

func (inst *Installer) CheckRuntimeStatus() (wsl2Installed, containerdReady, traefikReady bool) {
	wsl2Installed = inst.wsl.DistExists()

	if wsl2Installed {
		out, err := inst.wsl.Run("which containerd 2>/dev/null && echo OK")
		if err == nil && out != "" {
			containerdReady = true
		}
		out, err = inst.wsl.Run("which traefik 2>/dev/null && echo OK")
		if err == nil && out != "" {
			traefikReady = true
		}
	}
	return
}