package proxy

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/homeserv/homeserv/internal/wsl"
	"gopkg.in/yaml.v3"
)

var routeHostnamePattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

type RouteManager struct {
	wsl        *wsl.Manager
	dynamicDir string
	mu         sync.Mutex
}

type dynamicConfig struct {
	HTTP dynamicHTTP `yaml:"http"`
}

type dynamicHTTP struct {
	Routers  map[string]dynamicRouter  `yaml:"routers"`
	Services map[string]dynamicService `yaml:"services"`
}

type dynamicRouter struct {
	Rule        string      `yaml:"rule"`
	Service     string      `yaml:"service"`
	EntryPoints []string    `yaml:"entryPoints"`
	TLS         *dynamicTLS `yaml:"tls,omitempty"`
}

type dynamicTLS struct {
	CertResolver string `yaml:"certResolver"`
}

type dynamicService struct {
	LoadBalancer dynamicLoadBalancer `yaml:"loadBalancer"`
}

type dynamicLoadBalancer struct {
	Servers []dynamicServer `yaml:"servers"`
}

type dynamicServer struct {
	URL string `yaml:"url"`
}

func NewRouteManager(w *wsl.Manager) *RouteManager {
	return &RouteManager{wsl: w}
}

// NewRouteManagerAtDir creates a route manager for an explicit Traefik dynamic
// directory. It is useful for validation and embedded deployments.
func NewRouteManagerAtDir(w *wsl.Manager, dynamicDir string) *RouteManager {
	return &RouteManager{wsl: w, dynamicDir: dynamicDir}
}

func (rm *RouteManager) getDynamicDir() string {
	if rm.dynamicDir != "" {
		return rm.dynamicDir
	}
	return `\\wsl$\HomeServ\var\lib\homeserv\traefik\dynamic`
}

// RegisterEndpoint writes both HTTP and HTTPS routes for one endpoint. Each
// endpoint owns a distinct file and Traefik service, so domains on the same
// HomeServ service cannot overwrite one another.
func (rm *RouteManager) RegisterEndpoint(endpointID, domain, backendURL string) error {
	endpointID = strings.TrimSpace(endpointID)
	domain = strings.ToLower(strings.TrimSpace(domain))
	backendURL = strings.TrimSpace(backendURL)
	if endpointID == "" || len(endpointID) > 128 || strings.ContainsRune(endpointID, '\x00') {
		return fmt.Errorf("invalid endpoint ID")
	}
	if err := validateRouteHostname(domain); err != nil {
		return err
	}
	if err := validateBackendURL(backendURL); err != nil {
		return err
	}

	key := routeKey(endpointID)
	serviceName := "homeserv-" + key
	config := dynamicConfig{HTTP: dynamicHTTP{
		Routers: map[string]dynamicRouter{
			serviceName + "-https": {
				Rule:        "Host(`" + domain + "`)",
				Service:     serviceName,
				EntryPoints: []string{"websecure"},
				TLS:         &dynamicTLS{CertResolver: "letsencrypt"},
			},
			serviceName + "-http": {
				Rule:        "Host(`" + domain + "`)",
				Service:     serviceName,
				EntryPoints: []string{"web"},
			},
		},
		Services: map[string]dynamicService{
			serviceName: {
				LoadBalancer: dynamicLoadBalancer{
					Servers: []dynamicServer{{URL: backendURL}},
				},
			},
		},
	}}
	data, err := yaml.Marshal(config)
	if err != nil {
		return fmt.Errorf("marshal route config: %w", err)
	}

	rm.mu.Lock()
	defer rm.mu.Unlock()
	dir := rm.getDynamicDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create route directory: %w", err)
	}
	filePath := filepath.Join(dir, endpointRouteFilename(endpointID))
	if err := writeFileAtomic(filePath, data, 0644); err != nil {
		return fmt.Errorf("write endpoint route: %w", err)
	}
	return nil
}

func (rm *RouteManager) UnregisterRoute(endpointID string) error {
	endpointID = strings.TrimSpace(endpointID)
	if endpointID == "" || len(endpointID) > 128 || strings.ContainsRune(endpointID, '\x00') {
		return fmt.Errorf("invalid endpoint ID")
	}
	rm.mu.Lock()
	defer rm.mu.Unlock()
	return removeRouteFiles(rm.getDynamicDir(), endpointRouteFilename(endpointID))
}

// UnregisterLegacyServiceRoute removes files produced by HomeServ versions
// that keyed routes by service ID. Unsafe legacy IDs are deliberately ignored.
func (rm *RouteManager) UnregisterLegacyServiceRoute(serviceID string) error {
	serviceID = strings.TrimSpace(serviceID)
	if serviceID == "" || len(serviceID) > 128 || !isSafeLegacyID(serviceID) {
		return nil
	}
	rm.mu.Lock()
	defer rm.mu.Unlock()
	return removeRouteFiles(rm.getDynamicDir(), serviceID+".yaml", serviceID+"-http.yaml")
}

func routeKey(endpointID string) string {
	sum := sha256.Sum256([]byte(endpointID))
	return hex.EncodeToString(sum[:])
}

func endpointRouteFilename(endpointID string) string {
	return "endpoint-" + routeKey(endpointID) + ".yaml"
}

func validateRouteHostname(host string) error {
	if net.ParseIP(host) != nil {
		return nil
	}
	if len(host) == 0 || len(host) > 253 || !routeHostnamePattern.MatchString(host) || strings.Contains(host, "..") {
		return fmt.Errorf("invalid route hostname")
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return fmt.Errorf("invalid route hostname")
		}
	}
	return nil
}

func validateBackendURL(raw string) error {
	parsed, err := url.ParseRequestURI(raw)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("invalid backend URL")
	}
	if parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("invalid backend URL")
	}
	return nil
}

func isSafeLegacyID(id string) bool {
	for _, ch := range id {
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') ||
			(ch >= '0' && ch <= '9') || ch == '-' || ch == '_' {
			continue
		}
		return false
	}
	return true
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) (err error) {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, ".homeserv-route-*.tmp")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer func() {
		_ = temp.Close()
		_ = os.Remove(tempPath)
	}()
	if err := temp.Chmod(perm); err != nil {
		return err
	}
	if _, err := temp.Write(data); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(tempPath, path)
}

func removeRouteFiles(dir string, names ...string) error {
	var errs []error
	for _, name := range names {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("remove route files: %v", errs)
	}
	return nil
}
