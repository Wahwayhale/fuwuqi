package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDownloadVerifiedSuccess(t *testing.T) {
	t.Parallel()
	payload := []byte("MZ-valid-windows-executable")
	server := newDownloadServer(payload, checksumLine(payload), 0)
	defer server.Close()

	manager := testManager(server)
	path, err := manager.downloadVerified(context.Background(), server.URL+"/exe", server.URL+"/checksum", t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(payload) {
		t.Fatalf("downloaded payload = %q, want %q", got, payload)
	}
}

func TestDownloadVerifiedRejectsChecksumMismatch(t *testing.T) {
	t.Parallel()
	payload := []byte("MZ-valid-windows-executable")
	server := newDownloadServer(payload, strings.Repeat("0", 64), 0)
	defer server.Close()

	manager := testManager(server)
	_, err := manager.downloadVerified(context.Background(), server.URL+"/exe", server.URL+"/checksum", t.TempDir(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("error = %v, want checksum mismatch", err)
	}
}

func TestDownloadVerifiedRejectsOversizedExecutable(t *testing.T) {
	t.Parallel()
	payload := []byte("MZ")
	server := newDownloadServer(payload, checksumLine(payload), maxUpdateBytes+1)
	defer server.Close()

	manager := testManager(server)
	_, err := manager.downloadVerified(context.Background(), server.URL+"/exe", server.URL+"/checksum", t.TempDir(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "256 MB") {
		t.Fatalf("error = %v, want size limit error", err)
	}
}

func TestDownloadVerifiedRejectsInvalidPE(t *testing.T) {
	t.Parallel()
	payload := []byte("PK-not-an-executable")
	server := newDownloadServer(payload, checksumLine(payload), 0)
	defer server.Close()

	manager := testManager(server)
	_, err := manager.downloadVerified(context.Background(), server.URL+"/exe", server.URL+"/checksum", t.TempDir(), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "Windows PE") {
		t.Fatalf("error = %v, want PE validation error", err)
	}
}

func TestParseChecksumAcceptsOptionalFilename(t *testing.T) {
	t.Parallel()
	raw := strings.Repeat("a", 64) + "  " + executableAsset + "\n"
	digest, err := parseChecksum(raw)
	if err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(digest) != strings.Repeat("a", 64) {
		t.Fatalf("digest = %x", digest)
	}
}

func TestStartUpdateRejectsDuplicateTask(t *testing.T) {
	t.Parallel()
	manager := newDefaultManager()
	manager.status.InProgress = true
	manager.status.State = "downloading"
	_, err := manager.startUpdate()
	if err != ErrUpdateInProgress {
		t.Fatalf("error = %v, want ErrUpdateInProgress", err)
	}
}

func TestCheckUpdateWithStatusPreventsConcurrentTasks(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		startOnce.Do(func() { close(started) })
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"tag_name":"v%s","assets":[]}`, currentVersion)
	}))
	defer server.Close()
	defer unblock()

	manager := testManager(server)
	manager.apiURL = server.URL
	manager.status = UpdateStatus{
		State:      "failed",
		Message:    "old failure",
		Error:      "stale error",
		InProgress: false,
	}

	type checkResult struct {
		info *UpdateInfo
		err  error
	}
	resultCh := make(chan checkResult, 1)
	go func() {
		info, err := manager.checkUpdateWithStatus(context.Background())
		resultCh <- checkResult{info: info, err: err}
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("update check did not start")
	}

	status := manager.getStatus()
	if status.State != "checking" || !status.InProgress || status.Error != "" {
		t.Fatalf("status while checking = %+v", status)
	}
	if _, err := manager.checkUpdateWithStatus(context.Background()); err != ErrUpdateInProgress {
		t.Fatalf("duplicate check error = %v, want ErrUpdateInProgress", err)
	}
	if _, err := manager.startUpdate(); err != ErrUpdateInProgress {
		t.Fatalf("concurrent apply error = %v, want ErrUpdateInProgress", err)
	}

	unblock()
	select {
	case result := <-resultCh:
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.info == nil || result.info.HasUpdate {
			t.Fatalf("update info = %+v", result.info)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("update check did not finish")
	}

	status = manager.getStatus()
	if status.State != "idle" || status.InProgress || status.LatestVersion != currentVersion {
		t.Fatalf("status after checking = %+v", status)
	}
}

func TestCheckUpdateWithStatusRecordsFailureAndAllowsRetry(t *testing.T) {
	t.Parallel()
	var requests int
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		requests++
		requestNumber := requests
		mu.Unlock()
		if requestNumber == 1 {
			http.Error(w, "unavailable", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"tag_name":"v%s","assets":[]}`, currentVersion)
	}))
	defer server.Close()

	manager := testManager(server)
	manager.apiURL = server.URL
	_, err := manager.checkUpdateWithStatus(context.Background())
	if err == nil {
		t.Fatal("expected update check error")
	}
	status := manager.getStatus()
	if status.State != "failed" || status.InProgress || status.Error == "" {
		t.Fatalf("status after failed check = %+v", status)
	}

	info, err := manager.checkUpdateWithStatus(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info == nil || info.HasUpdate {
		t.Fatalf("update info after retry = %+v", info)
	}
	status = manager.getStatus()
	if status.State != "idle" || status.InProgress || status.Error != "" {
		t.Fatalf("status after retry = %+v", status)
	}
}

func TestCheckUpdateWithStatusCancellationReturnsToIdle(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"tag_name":"v%s","assets":[]}`, currentVersion)
	}))
	defer server.Close()

	manager := testManager(server)
	manager.apiURL = server.URL
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := manager.checkUpdateWithStatus(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	status := manager.getStatus()
	if status.State != "idle" || status.InProgress || status.Error != "" {
		t.Fatalf("status after cancellation = %+v", status)
	}
}

func TestStartUpdateBlocksManualCheckWithoutSelfBlocking(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		startOnce.Do(func() { close(started) })
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"tag_name":"v%s","assets":[]}`, currentVersion)
	}))
	defer server.Close()
	defer unblock()

	manager := testManager(server)
	manager.apiURL = server.URL
	status, err := manager.startUpdate()
	if err != nil {
		t.Fatal(err)
	}
	if status.State != "checking" || !status.InProgress {
		t.Fatalf("start status = %+v", status)
	}

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("update task did not reach the release check")
	}
	if _, err := manager.checkUpdateWithStatus(context.Background()); err != ErrUpdateInProgress {
		t.Fatalf("manual check error = %v, want ErrUpdateInProgress", err)
	}

	unblock()
	deadline := time.Now().Add(2 * time.Second)
	for {
		status = manager.getStatus()
		if !status.InProgress {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("update task did not finish: %+v", status)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if status.State != "idle" {
		t.Fatalf("final status = %+v", status)
	}
}

func TestValidateGitHubURLUsesExactHostAllowlist(t *testing.T) {
	t.Parallel()
	allowed := []string{
		"https://github.com/owner/repo/releases/download/v1/app.exe",
		"https://api.github.com/repos/owner/repo/releases/latest",
		"https://objects.githubusercontent.com/object",
		"https://release-assets.githubusercontent.com/object",
		"https://github-releases.githubusercontent.com/object",
	}
	for _, raw := range allowed {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := validateGitHubURL(u); err != nil {
			t.Errorf("validateGitHubURL(%q) = %v", raw, err)
		}
	}

	rejected := []string{
		"http://github.com/owner/repo",
		"https://user:pass@github.com/owner/repo",
		"https://github.com:444/owner/repo",
		"https://github.com.example.com/owner/repo",
		"https://attacker.githubusercontent.com/object",
	}
	for _, raw := range rejected {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if err := validateGitHubURL(u); err == nil {
			t.Errorf("validateGitHubURL(%q) unexpectedly succeeded", raw)
		}
	}
}

func TestFetchUpdateInfoRejectsUntrustedAssetURL(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"tag_name":"v99.0.0","assets":[`+
			`{"name":%q,"browser_download_url":"https://attacker.example/app.exe"},`+
			`{"name":%q,"browser_download_url":"https://attacker.example/app.exe.sha256"}]}`,
			executableAsset, checksumAsset)
	}))
	defer server.Close()

	manager := testManager(server)
	manager.apiURL = server.URL
	_, err := manager.fetchUpdateInfo(context.Background())
	if err == nil || !strings.Contains(err.Error(), "URL") {
		t.Fatalf("error = %v, want untrusted asset URL error", err)
	}
}

func TestCheckUpdateRequiresExactAssets(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, "{\"tag_name\":\"v99.0.0\",\"assets\":[{\"name\":\"homeserv-windows.exe\",\"browser_download_url\":%q}]}", serverURL(r)+"/exe")
	}))
	defer server.Close()
	manager := testManager(server)
	manager.apiURL = server.URL
	_, err := manager.fetchUpdateInfo(context.Background())
	if err == nil || !strings.Contains(err.Error(), checksumAsset) {
		t.Fatalf("error = %v, want missing exact assets error", err)
	}
}

func newDownloadServer(payload []byte, checksum string, declaredLength int64) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/checksum":
			_, _ = fmt.Fprintln(w, checksum)
		case "/exe":
			if declaredLength > 0 {
				w.Header().Set("Content-Length", fmt.Sprintf("%d", declaredLength))
			}
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
}

func testManager(server *httptest.Server) *Manager {
	base, _ := url.Parse(server.URL)
	return &Manager{
		client: server.Client(),
		validateURL: func(candidate *url.URL) error {
			if candidate.Scheme != base.Scheme || candidate.Host != base.Host {
				return fmt.Errorf("unexpected test URL")
			}
			return nil
		},
	}
}

func checksumLine(payload []byte) string {
	digest := sha256.Sum256(payload)
	return hex.EncodeToString(digest[:]) + "  " + executableAsset
}

func serverURL(r *http.Request) string {
	return "http://" + r.Host
}
