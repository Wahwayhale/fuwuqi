package servicelog

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/homeserv/homeserv/internal/database"
)

type fakeRuntime struct {
	mu     sync.Mutex
	output string
	calls  [][]string
}

func (f *fakeRuntime) RunArgsContextWithTimeout(
	_ context.Context,
	_ time.Duration,
	_ string,
	args ...string,
) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, append([]string(nil), args...))
	return f.output, nil
}

func TestCollectOncePersistsAndDeduplicatesTimestampedLogs(t *testing.T) {
	db := openServiceLogDB(t)
	defer db.Close()
	insertServiceLogTestService(t, db)

	now := time.Date(2026, 7, 17, 12, 0, 10, 0, time.UTC)
	runtime := &fakeRuntime{output: strings.Join([]string{
		"2026-07-17T12:00:00.123456789Z server started",
		"2026-07-17T12:00:01Z request complete",
		"",
	}, "\n")}
	manager := newManager(runtime, db)
	manager.now = func() time.Time { return now }

	manager.CollectOnce(context.Background())
	manager.CollectOnce(context.Background())

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM service_logs WHERE service_id='svc-logs'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("stored logs = %d, want 2", count)
	}
	var message, loggedAt string
	if err := db.QueryRow("SELECT message, logged_at FROM service_logs ORDER BY id LIMIT 1").Scan(&message, &loggedAt); err != nil {
		t.Fatal(err)
	}
	if message != "server started" || loggedAt != "2026-07-17T12:00:00.123456789Z" {
		t.Fatalf("first log = %q at %q", message, loggedAt)
	}
	if len(runtime.calls) != 2 || !containsArgument(runtime.calls[1], "--since") {
		t.Fatalf("collector calls = %#v", runtime.calls)
	}
}

func TestParseLogOutputKeepsUntimestampedLinesAndTruncatesUTF8Safely(t *testing.T) {
	collectedAt := time.Date(2026, 7, 17, 12, 0, 0, 0, time.UTC)
	longLine := strings.Repeat("界", maxLogLineBytes)
	logs, _ := parseLogOutput("container-1", "plain line\n"+longLine, collectedAt)
	if len(logs) != 2 || logs[0].message != "plain line" {
		t.Fatalf("parsed logs = %+v", logs)
	}
	if !strings.HasSuffix(logs[1].message, " [truncated]") {
		t.Fatal("long line was not marked as truncated")
	}
	if !utf8.ValidString(logs[1].message) {
		t.Fatal("truncated line is not valid UTF-8")
	}
}

func containsArgument(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

func openServiceLogDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "service-logs.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(); err != nil {
		db.Close()
		t.Fatal(err)
	}
	return db
}

func insertServiceLogTestService(t *testing.T, db *database.DB) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO services
		(id, name, project_type, runtime_version, status, container_id, port,
		project_source, project_path)
		VALUES ('svc-logs', 'Logs', 'nodejs', '20', 'running', 'container-1', 3000,
		'upload', '/tmp/project')`)
	if err != nil {
		t.Fatal(err)
	}
}
