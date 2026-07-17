package proxy

import (
	"fmt"
	"os"
	"path/filepath"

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