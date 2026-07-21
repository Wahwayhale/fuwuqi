package proxy

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestEndpointRoutesDoNotOverwriteEachOther(t *testing.T) {
	dir := t.TempDir()
	manager := NewRouteManagerAtDir(nil, dir)
	if err := manager.RegisterEndpoint("endpoint-a", "a.example.com", "http://10.0.0.2:3000"); err != nil {
		t.Fatal(err)
	}
	if err := manager.RegisterEndpoint("endpoint-b", "b.example.com", "http://10.0.0.2:3000"); err != nil {
		t.Fatal(err)
	}

	assertEndpointRoute(t, dir, "endpoint-a", "a.example.com", "http://10.0.0.2:3000")
	assertEndpointRoute(t, dir, "endpoint-b", "b.example.com", "http://10.0.0.2:3000")
	if err := manager.UnregisterRoute("endpoint-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, endpointRouteFilename("endpoint-a"))); !os.IsNotExist(err) {
		t.Fatalf("deleted endpoint route still exists: %v", err)
	}
	assertEndpointRoute(t, dir, "endpoint-b", "b.example.com", "http://10.0.0.2:3000")
}

func TestRegisterEndpointAtomicallyReplacesBackend(t *testing.T) {
	dir := t.TempDir()
	manager := NewRouteManagerAtDir(nil, dir)
	if err := manager.RegisterEndpoint("endpoint-update", "app.example.com", "http://10.0.0.2:3000"); err != nil {
		t.Fatal(err)
	}
	if err := manager.RegisterEndpoint("endpoint-update", "app.example.com", "http://10.0.0.3:3000"); err != nil {
		t.Fatal(err)
	}
	assertEndpointRoute(t, dir, "endpoint-update", "app.example.com", "http://10.0.0.3:3000")
	matches, err := filepath.Glob(filepath.Join(dir, ".homeserv-route-*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("temporary route files remain: %v", matches)
	}
}

func TestRegisterEndpointValidatesIdentifiersAndTargets(t *testing.T) {
	dir := t.TempDir()
	manager := NewRouteManagerAtDir(nil, dir)
	tests := []struct {
		id      string
		domain  string
		backend string
	}{
		{"", "app.example.com", "http://10.0.0.2:3000"},
		{"endpoint", "bad`domain.example", "http://10.0.0.2:3000"},
		{"endpoint", "app.example.com", "file:///etc/passwd"},
		{"endpoint", "app.example.com", "http://user:pass@10.0.0.2:3000"},
	}
	for _, test := range tests {
		if err := manager.RegisterEndpoint(test.id, test.domain, test.backend); err == nil {
			t.Fatalf("RegisterEndpoint(%q, %q, %q) succeeded", test.id, test.domain, test.backend)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("invalid routes created files: %v", entries)
	}
}

func TestConcurrentEndpointWritesRemainValid(t *testing.T) {
	dir := t.TempDir()
	manager := NewRouteManagerAtDir(nil, dir)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := manager.RegisterEndpoint("endpoint-concurrent", "app.example.com", "http://10.0.0.2:3000"); err != nil {
				t.Errorf("register endpoint: %v", err)
			}
		}()
	}
	wg.Wait()
	assertEndpointRoute(t, dir, "endpoint-concurrent", "app.example.com", "http://10.0.0.2:3000")
}

func TestUnregisterLegacyServiceRouteRejectsUnsafePath(t *testing.T) {
	dir := t.TempDir()
	manager := NewRouteManagerAtDir(nil, dir)
	legacyPath := filepath.Join(dir, "service-safe.yaml")
	if err := os.WriteFile(legacyPath, []byte("legacy"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := manager.UnregisterLegacyServiceRoute("service-safe"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("legacy route still exists: %v", err)
	}
	if err := manager.UnregisterLegacyServiceRoute("../outside"); err != nil {
		t.Fatal(err)
	}
}

func assertEndpointRoute(t *testing.T, dir, endpointID, domain, backend string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, endpointRouteFilename(endpointID)))
	if err != nil {
		t.Fatal(err)
	}
	var config dynamicConfig
	if err := yaml.Unmarshal(data, &config); err != nil {
		t.Fatalf("invalid route YAML: %v\n%s", err, data)
	}
	if len(config.HTTP.Routers) != 2 || len(config.HTTP.Services) != 1 {
		t.Fatalf("route config has %d routers and %d services", len(config.HTTP.Routers), len(config.HTTP.Services))
	}
	wantRule := "Host(`" + domain + "`)"
	for name, router := range config.HTTP.Routers {
		if router.Rule != wantRule {
			t.Fatalf("router %s rule = %q, want %q", name, router.Rule, wantRule)
		}
	}
	for _, service := range config.HTTP.Services {
		if len(service.LoadBalancer.Servers) != 1 || service.LoadBalancer.Servers[0].URL != backend {
			t.Fatalf("route backend = %+v, want %s", service.LoadBalancer.Servers, backend)
		}
	}
	if strings.Contains(string(data), endpointID) {
		t.Fatalf("raw endpoint ID leaked into Traefik identifiers: %s", data)
	}
}
