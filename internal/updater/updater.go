package updater

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	currentVersion     = "0.3.0"
	repoAPI            = "https://api.github.com/repos/Wahwayhale/fuwuqi/releases/latest"
	executableAsset    = "homeserv_windows_amd64.exe"
	checksumAsset      = executableAsset + ".sha256"
	maxUpdateBytes     = int64(256 << 20)
	maxChecksumBytes   = int64(4 << 10)
	maxReleaseBytes    = int64(2 << 20)
	manualCheckTimeout = 30 * time.Second
)

var ErrUpdateInProgress = errors.New("update already in progress")

type UpdateInfo struct {
	HasUpdate   bool   `json:"has_update"`
	CurrentVer  string `json:"current_version"`
	LatestVer   string `json:"latest_version"`
	DownloadURL string `json:"download_url"`
	ReleaseNote string `json:"release_note"`
	PublishedAt string `json:"published_at"`
	ChecksumURL string `json:"-"`
}

type UpdateStatus struct {
	State           string `json:"state"`
	Message         string `json:"message"`
	Error           string `json:"error,omitempty"`
	LatestVersion   string `json:"latest_version,omitempty"`
	DownloadedBytes int64  `json:"downloaded_bytes,omitempty"`
	TotalBytes      int64  `json:"total_bytes,omitempty"`
	InProgress      bool   `json:"in_progress"`
	UpdatedAt       string `json:"updated_at"`
}

type Manager struct {
	mu             sync.RWMutex
	status         UpdateStatus
	client         *http.Client
	apiURL         string
	validateURL    func(*url.URL) error
	executablePath func() (string, error)
	launch         func(string) error
	exit           func(int)
}

var defaultManager = newDefaultManager()

func newDefaultManager() *Manager {
	now := time.Now().UTC().Format(time.RFC3339)
	return &Manager{
		status: UpdateStatus{
			State:     "idle",
			Message:   "ready",
			UpdatedAt: now,
		},
		client: &http.Client{
			Timeout: 10 * time.Minute,
		},
		apiURL:         repoAPI,
		validateURL:    validateGitHubURL,
		executablePath: os.Executable,
		launch:         launchUpdater,
		exit:           os.Exit,
	}
}

func CheckUpdate(parent context.Context) (*UpdateInfo, error) {
	ctx, cancel := context.WithTimeout(parent, manualCheckTimeout)
	defer cancel()
	return defaultManager.checkUpdateWithStatus(ctx)
}

func ApplyUpdate() (UpdateStatus, error) {
	return defaultManager.startUpdate()
}

func GetStatus() UpdateStatus {
	return defaultManager.getStatus()
}

func (m *Manager) checkUpdateWithStatus(ctx context.Context) (*UpdateInfo, error) {
	if _, err := m.beginChecking(); err != nil {
		return nil, err
	}

	info, err := m.fetchUpdateInfo(ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			m.setStatus(UpdateStatus{
				State:   "idle",
				Message: "update check canceled",
			})
			return nil, err
		}
		m.fail("update check failed", err)
		return nil, err
	}

	message := "already on the latest version"
	if info.HasUpdate {
		message = "update available"
	}
	m.setStatus(UpdateStatus{
		State:         "idle",
		Message:       message,
		LatestVersion: info.LatestVer,
	})
	return info, nil
}

func (m *Manager) beginChecking() (UpdateStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.status.InProgress {
		return m.status, ErrUpdateInProgress
	}
	m.status = UpdateStatus{
		State:      "checking",
		Message:    "checking for updates",
		InProgress: true,
		UpdatedAt:  time.Now().UTC().Format(time.RFC3339),
	}
	return m.status, nil
}

func (m *Manager) startUpdate() (UpdateStatus, error) {
	status, err := m.beginChecking()
	if err != nil {
		return status, err
	}

	go m.runUpdate()
	return status, nil
}

func (m *Manager) runUpdate() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	info, err := m.fetchUpdateInfo(ctx)
	if err != nil {
		m.fail("update check failed", err)
		return
	}
	if !info.HasUpdate {
		m.setStatus(UpdateStatus{
			State:         "idle",
			Message:       "already on the latest version",
			LatestVersion: info.LatestVer,
		})
		return
	}

	m.setStatus(UpdateStatus{
		State:         "downloading",
		Message:       "downloading verified update package",
		LatestVersion: info.LatestVer,
		InProgress:    true,
	})

	exePath, err := m.executablePath()
	if err != nil {
		m.fail("cannot locate current executable", err)
		return
	}
	exePath, err = filepath.Abs(exePath)
	if err != nil {
		m.fail("cannot resolve current executable", err)
		return
	}

	newExePath, err := m.downloadVerified(ctx, info.DownloadURL, info.ChecksumURL, filepath.Dir(exePath), func(downloaded, total int64) {
		m.setStatus(UpdateStatus{
			State:           "downloading",
			Message:         "downloading verified update package",
			LatestVersion:   info.LatestVer,
			DownloadedBytes: downloaded,
			TotalBytes:      total,
			InProgress:      true,
		})
	}, func() {
		m.setStatus(UpdateStatus{
			State:         "verifying",
			Message:       "verifying update checksum and executable",
			LatestVersion: info.LatestVer,
			InProgress:    true,
		})
	})
	if err != nil {
		m.fail("update verification failed", err)
		return
	}

	batchPath, err := prepareReplacement(exePath, newExePath, os.Getpid())
	if err != nil {
		_ = os.Remove(newExePath)
		m.fail("cannot prepare executable replacement", err)
		return
	}

	m.setStatus(UpdateStatus{
		State:         "restarting",
		Message:       "update verified; restarting HomeServ",
		LatestVersion: info.LatestVer,
		InProgress:    true,
	})
	if err := m.launch(batchPath); err != nil {
		_ = os.Remove(batchPath)
		_ = os.Remove(newExePath)
		m.fail("cannot launch updater", err)
		return
	}
	m.exit(0)
}

func (m *Manager) fetchUpdateInfo(ctx context.Context) (*UpdateInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.apiURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create release request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "HomeServ/"+currentVersion)
	resp, err := m.do(req)
	if err != nil {
		return nil, fmt.Errorf("check update: %w", err)
	}
	defer resp.Body.Close()

	body, err := readResponse(resp, maxReleaseBytes)
	if err != nil {
		return nil, fmt.Errorf("check update: %w", err)
	}
	var release struct {
		TagName     string `json:"tag_name"`
		Body        string `json:"body"`
		PublishedAt string `json:"published_at"`
		Assets      []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &release); err != nil {
		return nil, fmt.Errorf("parse release: %w", err)
	}

	latestVer := strings.TrimPrefix(strings.TrimSpace(release.TagName), "v")
	comparison, err := compareVersions(latestVer, currentVersion)
	if err != nil {
		return nil, fmt.Errorf("invalid release version: %w", err)
	}
	info := &UpdateInfo{
		HasUpdate:   comparison > 0,
		CurrentVer:  currentVersion,
		LatestVer:   latestVer,
		ReleaseNote: release.Body,
		PublishedAt: release.PublishedAt,
	}
	if !info.HasUpdate {
		return info, nil
	}

	for _, asset := range release.Assets {
		switch asset.Name {
		case executableAsset:
			info.DownloadURL = asset.BrowserDownloadURL
		case checksumAsset:
			info.ChecksumURL = asset.BrowserDownloadURL
		}
	}
	if info.DownloadURL == "" || info.ChecksumURL == "" {
		return nil, fmt.Errorf("release must contain %s and %s", executableAsset, checksumAsset)
	}
	for _, asset := range []struct {
		name string
		raw  string
	}{
		{name: executableAsset, raw: info.DownloadURL},
		{name: checksumAsset, raw: info.ChecksumURL},
	} {
		candidate, err := url.Parse(asset.raw)
		if err != nil {
			return nil, fmt.Errorf("invalid %s URL: %w", asset.name, err)
		}
		if err := m.validateURL(candidate); err != nil {
			return nil, fmt.Errorf("invalid %s URL: %w", asset.name, err)
		}
	}
	return info, nil
}

func (m *Manager) downloadVerified(
	ctx context.Context,
	downloadURL string,
	checksumURL string,
	destinationDir string,
	progress func(int64, int64),
	verifying func(),
) (string, error) {
	expected, err := m.fetchChecksum(ctx, checksumURL)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return "", fmt.Errorf("create download request: %w", err)
	}
	req.Header.Set("User-Agent", "HomeServ/"+currentVersion)
	resp, err := m.do(req)
	if err != nil {
		return "", fmt.Errorf("download update: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download update: status %d", resp.StatusCode)
	}
	if resp.ContentLength > maxUpdateBytes {
		return "", fmt.Errorf("update exceeds 256 MB limit")
	}

	tmp, err := os.CreateTemp(destinationDir, ".homeserv-update-*.exe")
	if err != nil {
		return "", fmt.Errorf("create update file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}

	hasher := sha256.New()
	tracker := &progressWriter{total: resp.ContentLength, callback: progress}
	limited := io.LimitReader(resp.Body, maxUpdateBytes+1)
	written, err := io.Copy(io.MultiWriter(tmp, hasher, tracker), limited)
	if err != nil {
		cleanup()
		return "", fmt.Errorf("write update file: %w", err)
	}
	if written > maxUpdateBytes {
		cleanup()
		return "", fmt.Errorf("update exceeds 256 MB limit")
	}
	if written < 2 {
		cleanup()
		return "", fmt.Errorf("update executable is truncated")
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return "", fmt.Errorf("flush update file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("close update file: %w", err)
	}
	tracker.finish(written)
	if verifying != nil {
		verifying()
	}

	f, err := os.Open(tmpPath)
	if err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("open update file: %w", err)
	}
	var header [2]byte
	_, readErr := io.ReadFull(f, header[:])
	closeErr := f.Close()
	if readErr != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("read update executable header")
	}
	if header != [2]byte{'M', 'Z'} {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("update is not a valid Windows PE executable")
	}

	actual := hasher.Sum(nil)
	if subtle.ConstantTimeCompare(actual, expected) != 1 {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("SHA256 checksum mismatch")
	}
	return tmpPath, nil
}

func (m *Manager) fetchChecksum(ctx context.Context, checksumURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create checksum request: %w", err)
	}
	req.Header.Set("User-Agent", "HomeServ/"+currentVersion)
	resp, err := m.do(req)
	if err != nil {
		return nil, fmt.Errorf("download checksum: %w", err)
	}
	defer resp.Body.Close()
	body, err := readResponse(resp, maxChecksumBytes)
	if err != nil {
		return nil, fmt.Errorf("download checksum: %w", err)
	}
	digest, err := parseChecksum(string(body))
	if err != nil {
		return nil, err
	}
	return digest, nil
}

func (m *Manager) do(req *http.Request) (*http.Response, error) {
	if err := m.validateURL(req.URL); err != nil {
		return nil, err
	}
	client := *m.client
	previousRedirect := client.CheckRedirect
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return fmt.Errorf("too many redirects")
		}
		if err := m.validateURL(next.URL); err != nil {
			return err
		}
		if previousRedirect != nil {
			return previousRedirect(next, via)
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if err := m.validateURL(resp.Request.URL); err != nil {
		resp.Body.Close()
		return nil, err
	}
	return resp, nil
}

func (m *Manager) getStatus() UpdateStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.status
}

func (m *Manager) setStatus(status UpdateStatus) {
	status.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	m.mu.Lock()
	m.status = status
	m.mu.Unlock()
}

func (m *Manager) fail(message string, err error) {
	m.setStatus(UpdateStatus{
		State:      "failed",
		Message:    message,
		Error:      err.Error(),
		InProgress: false,
	})
}

type progressWriter struct {
	total    int64
	written  int64
	last     time.Time
	callback func(int64, int64)
}

func (w *progressWriter) Write(p []byte) (int, error) {
	w.written += int64(len(p))
	if w.callback != nil && (w.last.IsZero() || time.Since(w.last) >= 200*time.Millisecond) {
		w.callback(w.written, w.total)
		w.last = time.Now()
	}
	return len(p), nil
}

func (w *progressWriter) finish(written int64) {
	if w.callback != nil {
		w.callback(written, w.total)
	}
}

func readResponse(resp *http.Response, limit int64) ([]byte, error) {
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return nil, fmt.Errorf("response exceeds %d-byte limit", limit)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("response exceeds %d-byte limit", limit)
	}
	return body, nil
}

func parseChecksum(raw string) ([]byte, error) {
	fields := strings.Fields(raw)
	if len(fields) == 0 || len(fields[0]) != sha256.Size*2 {
		return nil, fmt.Errorf("invalid SHA256 checksum file")
	}
	digest, err := hex.DecodeString(fields[0])
	if err != nil || len(digest) != sha256.Size {
		return nil, fmt.Errorf("invalid SHA256 checksum file")
	}
	return digest, nil
}

func validateGitHubURL(u *url.URL) error {
	if u == nil || u.Scheme != "https" || u.User != nil {
		return fmt.Errorf("update URL must use HTTPS without credentials")
	}
	if port := u.Port(); port != "" && port != "443" {
		return fmt.Errorf("update URL must use the default HTTPS port")
	}
	host := strings.ToLower(u.Hostname())
	switch host {
	case "github.com",
		"api.github.com",
		"objects.githubusercontent.com",
		"release-assets.githubusercontent.com",
		"github-releases.githubusercontent.com":
		return nil
	default:
		return fmt.Errorf("update URL host is not trusted")
	}
}

func compareVersions(left, right string) (int, error) {
	a, err := parseVersion(left)
	if err != nil {
		return 0, err
	}
	b, err := parseVersion(right)
	if err != nil {
		return 0, err
	}
	for i := range a {
		if a[i] < b[i] {
			return -1, nil
		}
		if a[i] > b[i] {
			return 1, nil
		}
	}
	return 0, nil
}

func parseVersion(raw string) ([3]int, error) {
	var result [3]int
	raw = strings.TrimPrefix(strings.TrimSpace(raw), "v")
	raw = strings.SplitN(raw, "+", 2)[0]
	raw = strings.SplitN(raw, "-", 2)[0]
	parts := strings.Split(raw, ".")
	if len(parts) != len(result) {
		return result, fmt.Errorf("version %q must have three numeric parts", raw)
	}
	for i, part := range parts {
		value, err := strconv.Atoi(part)
		if err != nil || value < 0 {
			return result, fmt.Errorf("version %q is invalid", raw)
		}
		result[i] = value
	}
	return result, nil
}

func prepareReplacement(exePath, newExePath string, pid int) (string, error) {
	if runtime.GOOS != "windows" {
		return "", fmt.Errorf("self-update is only supported on Windows")
	}
	dir := filepath.Dir(exePath)
	batch, err := os.CreateTemp(dir, ".homeserv-update-*.cmd")
	if err != nil {
		return "", err
	}
	batchPath := batch.Name()
	content := fmt.Sprintf(`@echo off
timeout /t 2 /nobreak >nul
taskkill /pid %d /f >nul 2>&1
move /y "%s" "%s" >nul
if errorlevel 1 exit /b 1
start "" "%s"
del "%%~f0"
`, pid, escapeBatchPath(newExePath), escapeBatchPath(exePath), escapeBatchPath(exePath))
	if _, err := batch.WriteString(content); err != nil {
		batch.Close()
		_ = os.Remove(batchPath)
		return "", err
	}
	if err := batch.Close(); err != nil {
		_ = os.Remove(batchPath)
		return "", err
	}
	return batchPath, nil
}

func escapeBatchPath(path string) string {
	return strings.ReplaceAll(path, "%", "%%")
}

func launchUpdater(batchPath string) error {
	return exec.Command("cmd.exe", "/d", "/c", batchPath).Start()
}

func GetCurrentVersion() string {
	return currentVersion
}

func OSArch() string {
	return fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH)
}
