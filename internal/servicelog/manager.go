package servicelog

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/wsl"
)

const (
	defaultRetentionDays = 7
	maxRowsPerService    = 50000
	bootstrapTail        = 500
	incrementalTail      = 2000
	maxLogLineBytes      = 64 << 10
	collectorTimeout     = 15 * time.Second
	cleanupInterval      = time.Hour
)

type runtime interface {
	RunArgsContextWithTimeout(context.Context, time.Duration, string, ...string) (string, error)
}

type cursorState struct {
	containerID string
	timestamp   int64
}

type sourceLog struct {
	sourceKey string
	message   string
	loggedAt  time.Time
}

type serviceContainer struct {
	serviceID   string
	containerID string
}

type Manager struct {
	db      *database.DB
	runtime runtime
	now     func() time.Time

	mu          sync.Mutex
	cursors     map[string]cursorState
	nextCleanup time.Time
}

func NewManager(w *wsl.Manager, db *database.DB) *Manager {
	return newManager(w, db)
}

func newManager(r runtime, db *database.DB) *Manager {
	return &Manager{
		db:      db,
		runtime: r,
		now:     time.Now,
		cursors: make(map[string]cursorState),
	}
}

func (m *Manager) Start(interval time.Duration) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	go func() {
		m.CollectOnce(context.Background())
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			m.CollectOnce(context.Background())
		}
	}()
}

func (m *Manager) CollectOnce(ctx context.Context) {
	containers, err := m.loadContainers()
	if err != nil {
		return
	}

	var wg sync.WaitGroup
	semaphore := make(chan struct{}, 4)
	for _, container := range containers {
		container := container
		wg.Add(1)
		go func() {
			defer wg.Done()
			semaphore <- struct{}{}
			defer func() { <-semaphore }()
			_ = m.collectContainer(ctx, container)
		}()
	}
	wg.Wait()

	if m.cleanupDue(m.currentTime()) {
		_ = m.Cleanup()
	}
}

func (m *Manager) loadContainers() ([]serviceContainer, error) {
	rows, err := m.db.Query(`SELECT id, container_id FROM services
		WHERE container_id != '' AND status IN ('running', 'stopped', 'error', 'crashed')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	containers := make([]serviceContainer, 0)
	for rows.Next() {
		var item serviceContainer
		if err := rows.Scan(&item.serviceID, &item.containerID); err != nil {
			return nil, err
		}
		containers = append(containers, item)
	}
	return containers, rows.Err()
}

func (m *Manager) collectContainer(ctx context.Context, container serviceContainer) error {
	cursor, err := m.cursorFor(container)
	if err != nil {
		return err
	}
	args := []string{"logs", "--timestamps"}
	if cursor.timestamp == 0 {
		args = append(args, "--tail", fmt.Sprintf("%d", bootstrapTail))
	} else {
		since := time.Unix(0, cursor.timestamp).UTC().Format(time.RFC3339Nano)
		args = append(args, "--since", since, "--tail", fmt.Sprintf("%d", incrementalTail))
	}
	args = append(args, container.containerID)

	out, err := m.runtime.RunArgsContextWithTimeout(ctx, collectorTimeout, "nerdctl", args...)
	if err != nil {
		return err
	}
	collectedAt := m.currentTime().UTC()
	logs, maxTimestamp := parseLogOutput(container.containerID, out, collectedAt)
	if len(logs) > 0 {
		if err := m.insertLogs(container.serviceID, container.containerID, logs); err != nil {
			return err
		}
	}
	if maxTimestamp == 0 {
		maxTimestamp = collectedAt.UnixNano()
	}
	m.setCursor(container.serviceID, cursorState{containerID: container.containerID, timestamp: maxTimestamp})
	return nil
}

func (m *Manager) cursorFor(container serviceContainer) (cursorState, error) {
	m.mu.Lock()
	state, exists := m.cursors[container.serviceID]
	m.mu.Unlock()
	if exists && state.containerID == container.containerID {
		return state, nil
	}

	var latest sql.NullInt64
	err := m.db.QueryRow(`SELECT MAX(logged_at_unix_nano) FROM service_logs
		WHERE service_id = ? AND container_id = ?`, container.serviceID, container.containerID).Scan(&latest)
	if err != nil {
		return cursorState{}, err
	}
	state = cursorState{containerID: container.containerID}
	if latest.Valid {
		state.timestamp = latest.Int64
	}
	m.setCursor(container.serviceID, state)
	return state, nil
}

func (m *Manager) setCursor(serviceID string, state cursorState) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cursors == nil {
		m.cursors = make(map[string]cursorState)
	}
	m.cursors[serviceID] = state
}

func (m *Manager) insertLogs(serviceID, containerID string, logs []sourceLog) error {
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	statement, err := tx.Prepare(`INSERT OR IGNORE INTO service_logs
		(service_id, container_id, source_key, message, logged_at, logged_at_unix_nano)
		VALUES (?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer statement.Close()
	for _, item := range logs {
		if _, err := statement.Exec(
			serviceID, containerID, item.sourceKey, item.message,
			item.loggedAt.UTC().Format(time.RFC3339Nano), item.loggedAt.UnixNano(),
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func parseLogOutput(containerID, output string, collectedAt time.Time) ([]sourceLog, int64) {
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	occurrences := make(map[string]int)
	logs := make([]sourceLog, 0, len(lines))
	var maxTimestamp int64
	for index, raw := range lines {
		if raw == "" {
			continue
		}
		loggedAt := collectedAt.Add(time.Duration(index) * time.Nanosecond)
		message := raw
		if timestamp, remainder, found := strings.Cut(raw, " "); found {
			if parsed, err := time.Parse(time.RFC3339Nano, timestamp); err == nil {
				loggedAt = parsed
				message = remainder
			}
		}
		message = truncateLine(message)
		occurrences[raw]++
		hash := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d", containerID, raw, occurrences[raw])))
		logs = append(logs, sourceLog{
			sourceKey: hex.EncodeToString(hash[:]),
			message:   message,
			loggedAt:  loggedAt,
		})
		if timestamp := loggedAt.UnixNano(); timestamp > maxTimestamp {
			maxTimestamp = timestamp
		}
	}
	return logs, maxTimestamp
}

func truncateLine(message string) string {
	if len(message) <= maxLogLineBytes {
		return message
	}
	truncated := message[:maxLogLineBytes]
	for !utf8.ValidString(truncated) && len(truncated) > 0 {
		truncated = truncated[:len(truncated)-1]
	}
	return truncated + " [truncated]"
}

func (m *Manager) Cleanup() error {
	cutoff := m.currentTime().AddDate(0, 0, -defaultRetentionDays).UnixNano()
	if _, err := m.db.Exec("DELETE FROM service_logs WHERE logged_at_unix_nano < ?", cutoff); err != nil {
		return err
	}
	rows, err := m.db.Query("SELECT id FROM services")
	if err != nil {
		return err
	}
	serviceIDs := make([]string, 0)
	for rows.Next() {
		var serviceID string
		if err := rows.Scan(&serviceID); err != nil {
			rows.Close()
			return err
		}
		serviceIDs = append(serviceIDs, serviceID)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, serviceID := range serviceIDs {
		if _, err := m.db.Exec(`DELETE FROM service_logs WHERE id IN (
			SELECT id FROM service_logs WHERE service_id = ?
			ORDER BY id DESC LIMIT -1 OFFSET ?
		)`, serviceID, maxRowsPerService); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) cleanupDue(now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.nextCleanup.IsZero() && now.Before(m.nextCleanup) {
		return false
	}
	m.nextCleanup = now.Add(cleanupInterval)
	return true
}

func (m *Manager) currentTime() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}
