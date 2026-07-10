package tunnel

import (
	"fmt"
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

type TunnelStatus struct {
	Type   string `json:"type"`
	Active bool   `json:"active"`
	Domain string `json:"domain"`
	Error  string `json:"error,omitempty"`
}

type NetworkStatus struct {
	HasIPv6Public   bool   `json:"has_ipv6_public"`
	IPv6Address     string `json:"ipv6_address,omitempty"`
	CloudflareReady bool   `json:"cloudflare_ready"`
	TunnelActive    bool   `json:"tunnel_active"`
	TunnelType      string `json:"tunnel_type"`
	TunnelDomain    string `json:"tunnel_domain,omitempty"`
	FirewallOpen    bool   `json:"firewall_open"`
}

func (m *Manager) GetNetworkStatus() *NetworkStatus {
	status := &NetworkStatus{}

	hasIPv6, ipv6 := m.CheckIPv6Public()
	status.HasIPv6Public = hasIPv6
	status.IPv6Address = ipv6

	status.CloudflareReady = m.IsCloudflaredInstalled()
	status.TunnelActive = m.IsTunnelActive()

	if status.TunnelActive {
		if hasIPv6 {
			status.TunnelType = "ipv6"
			status.TunnelDomain = ipv6
		} else {
			status.TunnelType = "cloudflare"
		}
	}

	status.FirewallOpen = m.CheckFirewall()

	return status
}

func (m *Manager) CheckIPv6Public() (bool, string) {
	m.wsl.SetTimeout(10 * time.Second)
	defer m.wsl.SetTimeout(60 * time.Second)

	out, err := m.wsl.Run("curl -6 -s --max-time 5 https://ifconfig.co 2>/dev/null")
	if err != nil {
		return false, ""
	}
	ip := strings.TrimSpace(out)
	if ip != "" && strings.Contains(ip, ":") {
		return true, ip
	}
	return false, ""
}

func (m *Manager) IsCloudflaredInstalled() bool {
	out, err := m.wsl.Run("which cloudflared 2>/dev/null")
	if err != nil {
		return false
	}
	return strings.TrimSpace(out) != ""
}

func (m *Manager) IsTunnelActive() bool {
	out, err := m.wsl.Run("pgrep -f cloudflared 2>/dev/null")
	if err != nil {
		return false
	}
	return strings.TrimSpace(out) != ""
}

func (m *Manager) StartQuickTunnel() (*TunnelStatus, error) {
	if !m.IsCloudflaredInstalled() {
		return nil, fmt.Errorf("cloudflared not installed")
	}

	_, err := m.wsl.Run("nohup cloudflared tunnel --url http://localhost:80 > /var/log/cloudflared.log 2>&1 &")
	if err != nil {
		return nil, fmt.Errorf("start tunnel: %w", err)
	}

	time.Sleep(3 * time.Second)

	out, _ := m.wsl.Run("cat /var/log/cloudflared.log 2>/dev/null | head -20")
	domain := extractDomain(out)

	return &TunnelStatus{
		Type:   "cloudflare",
		Active: true,
		Domain: domain,
	}, nil
}

func (m *Manager) StopTunnel() error {
	_, err := m.wsl.Run("pkill -f cloudflared 2>/dev/null")
	return err
}

func (m *Manager) GetStatus() *TunnelStatus {
	if hasIPv6, ip := m.CheckIPv6Public(); hasIPv6 {
		return &TunnelStatus{
			Type:   "ipv6",
			Active: true,
			Domain: ip,
		}
	}

	if m.IsTunnelActive() {
		return &TunnelStatus{
			Type:   "cloudflare",
			Active: true,
		}
	}

	return &TunnelStatus{
		Type:   "none",
		Active: false,
	}
}

func (m *Manager) CheckFirewall() bool {
	out, err := m.wsl.Run("netsh.exe advfirewall firewall show rule name=\"HomeServ-HTTP\" 2>/dev/null")
	if err != nil {
		return false
	}
	return strings.Contains(out, "HomeServ-HTTP")
}

func (m *Manager) OpenFirewall() error {
	_, err := m.wsl.Run(`netsh.exe advfirewall firewall add rule name="HomeServ-HTTP" dir=in action=allow protocol=TCP localport=80`)
	if err != nil {
		return fmt.Errorf("open firewall port 80: %w", err)
	}
	_, err = m.wsl.Run(`netsh.exe advfirewall firewall add rule name="HomeServ-HTTPS" dir=in action=allow protocol=TCP localport=443`)
	if err != nil {
		return fmt.Errorf("open firewall port 443: %w", err)
	}
	return nil
}

func extractDomain(output string) string {
	lines := strings.Split(output, "\n")
	for _, line := range lines {
		if strings.Contains(line, "trycloudflare.com") {
			parts := strings.Fields(line)
			for _, p := range parts {
				if strings.HasSuffix(p, "trycloudflare.com") {
					return p
				}
			}
		}
	}
	return ""
}
