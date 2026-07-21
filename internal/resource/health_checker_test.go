package resource

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/homeserv/homeserv/internal/database"
)

type fakeHealthRuntime struct {
	mu         sync.Mutex
	probeErr   error
	processErr error
	restarts   int
}

func (f *fakeHealthRuntime) RunArgs(executable string, args ...string) (string, error) {
	if executable != "nerdctl" || len(args) == 0 {
		return "", nil
	}
	switch args[0] {
	case "ps":
		if f.processErr != nil {
			return "", f.processErr
		}
		return "container-1\n", nil
	case "restart", "start":
		f.mu.Lock()
		f.restarts++
		f.mu.Unlock()
		return "container-1", nil
	default:
		return "", nil
	}
}

func (f *fakeHealthRuntime) RunArgsContextWithTimeout(
	ctx context.Context,
	_ time.Duration,
	executable string,
	args ...string,
) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if executable == "nerdctl" && len(args) > 0 && args[0] == "inspect" {
		return `[{"NetworkSettings":{"Networks":{"homeserv_internal":{"IPAddress":"172.20.0.8"}}}}]`, nil
	}
	if executable == "bash" {
		return "", f.probeErr
	}
	return "", nil
}

func (f *fakeHealthRuntime) restartCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.restarts
}

func TestAddAlertUpdatesMatchingUnresolvedAlert(t *testing.T) {
	db, err := database.Open(filepath.Join(t.TempDir(), "alerts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(); err != nil {
		t.Fatal(err)
	}
	checker := &HealthChecker{db: db}
	checker.addAlert("", "warning", "host:memory-high", "memory 91%")
	checker.addAlert("", "critical", "host:memory-high", "memory 96%")

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM alerts WHERE resolved = 0").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("unresolved alerts = %d, want 1", count)
	}
	var level, message string
	if err := db.QueryRow("SELECT level, message FROM alerts WHERE fingerprint = 'host:memory-high'").Scan(&level, &message); err != nil {
		t.Fatal(err)
	}
	if level != "critical" || message != "memory 96%" {
		t.Fatalf("alert = (%q, %q)", level, message)
	}

	if _, err := db.Exec("UPDATE alerts SET resolved = 1 WHERE fingerprint = 'host:memory-high'"); err != nil {
		t.Fatal(err)
	}
	checker.addAlert("", "warning", "host:memory-high", "memory 92%")
	if err := db.QueryRow("SELECT COUNT(*) FROM alerts").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("all alerts = %d, want 2", count)
	}
}

func TestHealthCheckRestartsOnlyAfterConsecutiveFailureThreshold(t *testing.T) {
	db := openHealthCheckerDB(t)
	defer db.Close()
	insertMonitoredService(t, db, "svc-threshold", 2)

	now := time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC)
	runtime := &fakeHealthRuntime{probeErr: errors.New("connection refused")}
	checker := &HealthChecker{
		runtime:     runtime,
		db:          db,
		now:         func() time.Time { return now },
		probeStates: make(map[string]probeState),
	}

	checker.checkAll()
	if got := runtime.restartCount(); got != 0 {
		t.Fatalf("restarts after first failure = %d, want 0", got)
	}
	now = now.Add(5 * time.Second)
	checker.checkAll()
	if got := runtime.restartCount(); got != 1 {
		t.Fatalf("restarts after threshold = %d, want 1", got)
	}
	var restartCount int
	if err := db.QueryRow("SELECT restart_count FROM services WHERE id='svc-threshold'").Scan(&restartCount); err != nil {
		t.Fatal(err)
	}
	if restartCount != 1 {
		t.Fatalf("stored restart count = %d, want 1", restartCount)
	}
}

func TestHealthCheckSuccessResetsConsecutiveFailures(t *testing.T) {
	db := openHealthCheckerDB(t)
	defer db.Close()
	insertMonitoredService(t, db, "svc-reset", 2)

	now := time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC)
	runtime := &fakeHealthRuntime{probeErr: errors.New("timeout")}
	checker := &HealthChecker{
		runtime:     runtime,
		db:          db,
		now:         func() time.Time { return now },
		probeStates: make(map[string]probeState),
	}

	checker.checkAll()
	runtime.probeErr = nil
	now = now.Add(5 * time.Second)
	checker.checkAll()
	runtime.probeErr = errors.New("timeout")
	now = now.Add(5 * time.Second)
	checker.checkAll()
	if got := runtime.restartCount(); got != 0 {
		t.Fatalf("restarts after failure-success-failure = %d, want 0", got)
	}
}

func TestRuntimeInspectionErrorDoesNotMarkServiceCrashed(t *testing.T) {
	db := openHealthCheckerDB(t)
	defer db.Close()
	insertMonitoredService(t, db, "svc-runtime-error", 1)

	checker := &HealthChecker{
		runtime:     &fakeHealthRuntime{processErr: errors.New("runtime unavailable")},
		db:          db,
		probeStates: make(map[string]probeState),
	}
	checker.checkAll()

	var status string
	if err := db.QueryRow("SELECT status FROM services WHERE id='svc-runtime-error'").Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "running" {
		t.Fatalf("status = %q, want running", status)
	}
}

func openHealthCheckerDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "health-checker.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(); err != nil {
		db.Close()
		t.Fatal(err)
	}
	return db
}

func insertMonitoredService(t *testing.T, db *database.DB, id string, threshold int) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO services
		(id, name, project_type, runtime_version, status, container_id, port,
		project_source, project_path, health_check_interval_seconds,
		health_check_failure_threshold)
		VALUES (?, ?, 'nodejs', '20', 'running', 'container-1', 3000,
		'upload', '/tmp/project', 5, ?)`, id, id, threshold)
	if err != nil {
		t.Fatal(err)
	}
}
