package api

import (
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	runtimeVersionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
	gitBranchPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)
	envKeyPattern         = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	hostnamePattern       = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
	scpGitURLPattern      = regexp.MustCompile(`^git@[A-Za-z0-9.-]+:[A-Za-z0-9._/-]+(?:\.git)?$`)
)

func validateRuntimeVersion(version string) error {
	if !runtimeVersionPattern.MatchString(version) {
		return fmt.Errorf("invalid runtime version")
	}
	return nil
}

func validateGitBranch(branch string) error {
	if !gitBranchPattern.MatchString(branch) || strings.Contains(branch, "..") ||
		strings.Contains(branch, "//") || strings.Contains(branch, "@{") ||
		strings.HasSuffix(branch, "/") || strings.HasSuffix(branch, ".") || strings.HasSuffix(branch, ".lock") {
		return fmt.Errorf("invalid git branch")
	}
	return nil
}

func validateGitURL(raw string) error {
	if scpGitURLPattern.MatchString(raw) {
		return nil
	}
	u, err := url.ParseRequestURI(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "ssh") {
		return fmt.Errorf("git URL must use https or ssh")
	}
	if u.User != nil && u.User.String() != "git" {
		return fmt.Errorf("credentials are not allowed in git URL")
	}
	return nil
}

func validateEnvKey(key string) error {
	if !envKeyPattern.MatchString(key) {
		return fmt.Errorf("invalid environment variable name")
	}
	return nil
}

func validateHostname(host string) error {
	if net.ParseIP(host) != nil {
		return nil
	}
	if len(host) > 253 || !hostnamePattern.MatchString(host) || strings.Contains(host, "..") {
		return fmt.Errorf("invalid hostname")
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return fmt.Errorf("invalid hostname")
		}
	}
	return nil
}

func validatePort(port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535")
	}
	return nil
}

func validateServiceName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 64 || strings.ContainsAny(name, "\r\n\t") {
		return fmt.Errorf("invalid service name")
	}
	return nil
}

func validateServiceResources(memoryMB, diskGB int, cpuLimit float64) error {
	if memoryMB < 64 || memoryMB > 32768 || diskGB < 1 || diskGB > 1024 || cpuLimit <= 0 || cpuLimit > 64 {
		return fmt.Errorf("invalid resource limits")
	}
	return nil
}

func validateProjectType(projectType string) error {
	allowed := map[string]bool{
		"nodejs": true, "python": true, "java": true, "go": true,
		"docker": true, "static": true,
	}
	if !allowed[projectType] {
		return fmt.Errorf("unsupported project type")
	}
	return nil
}

func pathWithinRoot(root, candidate string) bool {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	candidateAbs, err := filepath.Abs(candidate)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(rootAbs, candidateAbs)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
