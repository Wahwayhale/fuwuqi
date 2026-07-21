package healthcheck

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	TypeTCP  = "tcp"
	TypeHTTP = "http"
)

type Config struct {
	Type             string `json:"type"`
	Path             string `json:"path"`
	ExpectedStatus   int    `json:"expected_status"`
	TimeoutSeconds   int    `json:"timeout_seconds"`
	IntervalSeconds  int    `json:"interval_seconds"`
	FailureThreshold int    `json:"failure_threshold"`
}

func DefaultConfig() Config {
	return Config{
		Type:             TypeTCP,
		Path:             "/",
		ExpectedStatus:   200,
		TimeoutSeconds:   3,
		IntervalSeconds:  30,
		FailureThreshold: 3,
	}
}

func Normalize(config Config) Config {
	defaults := DefaultConfig()
	config.Type = strings.ToLower(strings.TrimSpace(config.Type))
	if config.Type == "" {
		config.Type = defaults.Type
	}
	config.Path = strings.TrimSpace(config.Path)
	if config.Path == "" {
		config.Path = defaults.Path
	}
	if config.ExpectedStatus == 0 {
		config.ExpectedStatus = defaults.ExpectedStatus
	}
	if config.TimeoutSeconds == 0 {
		config.TimeoutSeconds = defaults.TimeoutSeconds
	}
	if config.IntervalSeconds == 0 {
		config.IntervalSeconds = defaults.IntervalSeconds
	}
	if config.FailureThreshold == 0 {
		config.FailureThreshold = defaults.FailureThreshold
	}
	return config
}

func Validate(config Config) error {
	config = Normalize(config)
	if config.Type != TypeTCP && config.Type != TypeHTTP {
		return fmt.Errorf("health check type must be tcp or http")
	}
	if config.TimeoutSeconds < 1 || config.TimeoutSeconds > 30 {
		return fmt.Errorf("health check timeout must be between 1 and 30 seconds")
	}
	if config.IntervalSeconds < 5 || config.IntervalSeconds > 300 {
		return fmt.Errorf("health check interval must be between 5 and 300 seconds")
	}
	if config.FailureThreshold < 1 || config.FailureThreshold > 10 {
		return fmt.Errorf("health check failure threshold must be between 1 and 10")
	}
	if config.ExpectedStatus < 100 || config.ExpectedStatus > 599 {
		return fmt.Errorf("health check expected status must be between 100 and 599")
	}
	if len(config.Path) > 2048 || !strings.HasPrefix(config.Path, "/") || strings.HasPrefix(config.Path, "//") || strings.ContainsAny(config.Path, "\r\n\x00") {
		return fmt.Errorf("health check path must be a valid absolute path")
	}
	if config.Type == TypeHTTP {
		parsed, err := url.ParseRequestURI(config.Path)
		if err != nil || parsed.IsAbs() || parsed.Host != "" {
			return fmt.Errorf("health check path must be a valid absolute path")
		}
	}
	return nil
}

type Runner interface {
	RunArgsContextWithTimeout(context.Context, time.Duration, string, ...string) (string, error)
}

func Probe(ctx context.Context, runner Runner, host string, port int, config Config) (string, error) {
	config = Normalize(config)
	if err := Validate(config); err != nil {
		return "", err
	}
	if net.ParseIP(host) == nil {
		return "", fmt.Errorf("health check host is invalid")
	}
	if port < 1 || port > 65535 {
		return "", fmt.Errorf("health check port must be between 1 and 65535")
	}
	timeout := time.Duration(config.TimeoutSeconds) * time.Second
	if config.Type == TypeTCP {
		command := fmt.Sprintf("exec 3<>/dev/tcp/%s/%d", host, port)
		if _, err := runner.RunArgsContextWithTimeout(ctx, timeout, "bash", "-c", command); err != nil {
			return "", fmt.Errorf("TCP probe failed: %w", err)
		}
		return fmt.Sprintf("TCP health check passed on %s:%d", host, port), nil
	}

	target := "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + config.Path
	out, err := runner.RunArgsContextWithTimeout(
		ctx,
		timeout,
		"curl",
		"--silent",
		"--show-error",
		"--output", "/dev/null",
		"--max-time", strconv.Itoa(config.TimeoutSeconds),
		"--write-out", "%{http_code}",
		"--", target,
	)
	if err != nil {
		return "", fmt.Errorf("HTTP probe failed: %w", err)
	}
	status, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return "", fmt.Errorf("HTTP probe returned invalid status %q", strings.TrimSpace(out))
	}
	if status != config.ExpectedStatus {
		return "", fmt.Errorf("HTTP probe returned %d, expected %d", status, config.ExpectedStatus)
	}
	return fmt.Sprintf("HTTP health check passed with status %d on %s", status, config.Path), nil
}
