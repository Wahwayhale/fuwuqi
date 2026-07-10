package proxy

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/homeserv/homeserv/internal/wsl"
)

type RouteManager struct {
	wsl *wsl.Manager
}

func NewRouteManager(w *wsl.Manager) *RouteManager {
	return &RouteManager{wsl: w}
}

func (rm *RouteManager) getDynamicDir() string {
	return `\\wsl$\HomeServ\var\lib\homeserv\traefik\dynamic`
}

func (rm *RouteManager) RegisterRoute(serviceID, domain, backendURL string) error {
	yaml := fmt.Sprintf(`http:
  routers:
    %s:
      rule: "Host(`+"`"+`%s`+"`"+`)"
      service: %s
      entryPoints:
        - websecure
      tls:
        certResolver: letsencrypt
  services:
    %s:
      loadBalancer:
        servers:
          - url: "%s"
`, serviceID, domain, serviceID, serviceID, backendURL)

	dir := rm.getDynamicDir()
	os.MkdirAll(dir, 0755)

	filePath := filepath.Join(dir, serviceID+".yaml")
	return os.WriteFile(filePath, []byte(yaml), 0644)
}

func (rm *RouteManager) RegisterHTTPRoute(serviceID, domain, backendURL string) error {
	yaml := fmt.Sprintf(`http:
  routers:
    %s-http:
      rule: "Host(`+"`"+`%s`+"`"+`)"
      service: %s
      entryPoints:
        - web
  services:
    %s:
      loadBalancer:
        servers:
          - url: "%s"
`, serviceID, domain, serviceID, serviceID, backendURL)

	dir := rm.getDynamicDir()
	os.MkdirAll(dir, 0755)

	filePath := filepath.Join(dir, serviceID+"-http.yaml")
	return os.WriteFile(filePath, []byte(yaml), 0644)
}

func (rm *RouteManager) UnregisterRoute(serviceID string) error {
	dir := rm.getDynamicDir()

	files := []string{
		filepath.Join(dir, serviceID+".yaml"),
		filepath.Join(dir, serviceID+"-http.yaml"),
	}

	for _, f := range files {
		if _, err := os.Stat(f); err == nil {
			os.Remove(f)
		}
	}
	return nil
}

func (rm *RouteManager) IsTraefikRunning() bool {
	out, err := rm.wsl.Run("pgrep -x traefik")
	if err != nil {
		return false
	}
	return strings.TrimSpace(out) != ""
}

func (rm *RouteManager) StartTraefik() error {
	_, err := rm.wsl.Run("nohup traefik --configFile=/etc/homeserv/traefik.yml > /var/log/traefik.log 2>&1 &")
	return err
}

func (rm *RouteManager) StopTraefik() error {
	_, err := rm.wsl.Run("pkill -x traefik")
	return err
}

func (rm *RouteManager) EnsureTraefikRunning() error {
	if rm.IsTraefikRunning() {
		return nil
	}
	return rm.StartTraefik()
}