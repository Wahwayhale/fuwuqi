package backup

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/wsl"
	"github.com/robfig/cron/v3"
)

const (
	DefaultBackupCron = "0 3 * * *"
	backupTimeout     = 5 * time.Minute
	drillTimeout      = 10 * time.Minute
)

var backupSequence atomic.Uint64

type runtime interface {
	RunWithTimeout(time.Duration, string) (string, error)
	RunArgs(string, ...string) (string, error)
	RunArgsWithTimeout(time.Duration, string, ...string) (string, error)
}

// Manager handles database backup, verification, recovery drills, and restore operations.
type Manager struct {
	runtime runtime
	db      *database.DB
	now     func() time.Time
	sleep   func(time.Duration)

	scheduleMu sync.Mutex
	scheduler  *cron.Cron
	runningMu  sync.Mutex
	running    map[string]struct{}
}

func NewManager(w *wsl.Manager, db *database.DB) *Manager {
	return newManager(w, db)
}

func newManager(r runtime, db *database.DB) *Manager {
	return &Manager{
		runtime: r,
		db:      db,
		now:     time.Now,
		sleep:   time.Sleep,
		running: make(map[string]struct{}),
	}
}

// Backup creates and immediately verifies a backup of the specified database.
func (m *Manager) Backup(dbID string) error {
	if !m.beginOperation(dbID) {
		return fmt.Errorf("another backup operation is running for database %s", dbID)
	}
	defer m.finishOperation(dbID)

	var dbType, containerID string
	if err := m.db.QueryRow("SELECT db_type, container_id FROM databases WHERE id = ?", dbID).Scan(&dbType, &containerID); err != nil {
		return fmt.Errorf("database not found: %w", err)
	}
	if containerID == "" {
		return fmt.Errorf("database has no container")
	}

	now := m.currentTime()
	sequence := backupSequence.Add(1)
	backupID := fmt.Sprintf("%d-%d", now.UnixNano(), sequence)
	backupDir := "/var/lib/homeserv/backups"
	fileName := fmt.Sprintf("%s_%s_%s_%d", dbType, dbID, now.Format("20060102_150405_000000000"), sequence)
	backupPath := fmt.Sprintf("%s/%s", backupDir, fileName)
	if _, err := m.runtime.RunArgs("mkdir", "-p", backupDir); err != nil {
		return fmt.Errorf("create backup directory: %w", err)
	}

	command, actualPath, err := backupCommand(dbType, containerID, backupPath)
	if err != nil {
		return err
	}
	if _, err := m.runtime.RunWithTimeout(backupTimeout, command); err != nil {
		m.recordFailedBackup(backupID, dbID, actualPath, "backup command failed: "+err.Error())
		return fmt.Errorf("backup command failed: %w", err)
	}

	sizeBytes, err := m.fileSize(actualPath)
	if err != nil {
		m.recordFailedBackup(backupID, dbID, actualPath, err.Error())
		return err
	}
	checksum, err := m.fileChecksum(actualPath)
	if err != nil {
		m.recordFailedBackup(backupID, dbID, actualPath, err.Error())
		return err
	}
	sizeMB := float64(sizeBytes) / (1024 * 1024)
	_, err = m.db.Exec(`INSERT INTO backups
		(id, database_id, file_path, file_size_mb, status, checksum_sha256, verification_status)
		VALUES (?, ?, ?, ?, 'success', ?, 'pending')`,
		backupID, dbID, actualPath, sizeMB, checksum,
	)
	if err != nil {
		return fmt.Errorf("save backup record: %w", err)
	}
	if err := m.Verify(dbID, backupID); err != nil {
		return fmt.Errorf("backup verification failed: %w", err)
	}
	m.cleanOldBackups(dbID)
	return nil
}

func backupCommand(dbType, containerID, backupPath string) (string, string, error) {
	container := shellQuote(containerID)
	switch dbType {
	case "mysql":
		path := backupPath + ".sql"
		return fmt.Sprintf("nerdctl exec %s sh -c 'exec mysqldump -uroot -p\"$MYSQL_ROOT_PASSWORD\" --all-databases' > %s", container, shellQuote(path)), path, nil
	case "postgresql":
		path := backupPath + ".sql"
		return fmt.Sprintf("nerdctl exec %s sh -c 'exec env PGPASSWORD=\"$POSTGRES_PASSWORD\" pg_dumpall -U postgres' > %s", container, shellQuote(path)), path, nil
	case "redis":
		path := backupPath + ".rdb"
		return fmt.Sprintf("nerdctl exec %s sh -c 'redis-cli -a \"$REDIS_PASSWORD\" --no-auth-warning SAVE' && nerdctl cp %s:/data/dump.rdb %s", container, container, shellQuote(path)), path, nil
	case "mongodb":
		path := backupPath + ".archive"
		return fmt.Sprintf("nerdctl exec %s sh -c 'exec mongodump --username \"$MONGO_INITDB_ROOT_USERNAME\" --password \"$MONGO_INITDB_ROOT_PASSWORD\" --authenticationDatabase admin --archive --quiet' > %s", container, shellQuote(path)), path, nil
	default:
		return "", "", fmt.Errorf("unsupported database type: %s", dbType)
	}
}

// Verify checks file existence, size, checksum, and database-specific format markers.
func (m *Manager) Verify(dbID, backupID string) error {
	var dbType, filePath, status, storedChecksum string
	if err := m.db.QueryRow(`SELECT databases.db_type, backups.file_path, backups.status,
		backups.checksum_sha256 FROM backups JOIN databases ON databases.id = backups.database_id
		WHERE backups.id = ? AND backups.database_id = ?`, backupID, dbID).Scan(
		&dbType, &filePath, &status, &storedChecksum,
	); err != nil {
		return fmt.Errorf("backup not found: %w", err)
	}
	if status != "success" {
		return m.markVerificationFailed(dbID, backupID, fmt.Errorf("backup status is %s", status))
	}
	if _, err := m.fileSize(filePath); err != nil {
		return m.markVerificationFailed(dbID, backupID, err)
	}
	checksum, err := m.fileChecksum(filePath)
	if err != nil {
		return m.markVerificationFailed(dbID, backupID, err)
	}
	if storedChecksum != "" && !strings.EqualFold(storedChecksum, checksum) {
		return m.markVerificationFailed(dbID, backupID, fmt.Errorf("SHA-256 checksum mismatch"))
	}
	if err := m.verifyFormat(dbType, filePath); err != nil {
		return m.markVerificationFailed(dbID, backupID, err)
	}
	_, err = m.db.Exec(`UPDATE backups SET checksum_sha256=?, verification_status='verified',
		verified_at=?, verification_error='' WHERE id=? AND database_id=?`,
		checksum, m.currentTime().UTC().Format(time.RFC3339), backupID, dbID,
	)
	if err != nil {
		return err
	}
	m.resolveAlert("database:" + dbID + ":backup-integrity")
	return nil
}

func (m *Manager) fileSize(filePath string) (int64, error) {
	out, err := m.runtime.RunArgsWithTimeout(30*time.Second, "stat", "-c", "%s", filePath)
	if err != nil || strings.TrimSpace(out) == "" {
		return 0, fmt.Errorf("backup file is missing")
	}
	var sizeBytes int64
	if _, err := fmt.Sscanf(strings.TrimSpace(out), "%d", &sizeBytes); err != nil || sizeBytes <= 0 {
		return 0, fmt.Errorf("backup file is empty")
	}
	return sizeBytes, nil
}

func (m *Manager) fileChecksum(filePath string) (string, error) {
	out, err := m.runtime.RunArgsWithTimeout(time.Minute, "sha256sum", filePath)
	if err != nil {
		return "", fmt.Errorf("calculate backup checksum: %w", err)
	}
	fields := strings.Fields(out)
	if len(fields) == 0 || len(fields[0]) != 64 {
		return "", fmt.Errorf("invalid backup checksum output")
	}
	return strings.ToLower(fields[0]), nil
}

func (m *Manager) verifyFormat(dbType, filePath string) error {
	switch dbType {
	case "mysql", "postgresql":
		head, err := m.runtime.RunArgsWithTimeout(30*time.Second, "head", "-c", "65536", filePath)
		if err != nil {
			return fmt.Errorf("read SQL backup header: %w", err)
		}
		upper := strings.ToUpper(head)
		if strings.ContainsRune(head, '\x00') ||
			(!strings.Contains(upper, "CREATE") && !strings.Contains(upper, "INSERT") &&
				!strings.Contains(upper, "SET ") && !strings.Contains(upper, "--")) {
			return fmt.Errorf("SQL backup does not contain recognizable dump content")
		}
	case "redis":
		header, err := m.runtime.RunArgsWithTimeout(30*time.Second, "head", "-c", "5", filePath)
		if err != nil || header != "REDIS" {
			return fmt.Errorf("Redis backup has an invalid RDB header")
		}
	case "mongodb":
		// MongoDB archives are binary; checksum and an isolated restore drill provide validation.
	default:
		return fmt.Errorf("unsupported database type: %s", dbType)
	}
	return nil
}

func (m *Manager) markVerificationFailed(dbID, backupID string, verifyErr error) error {
	message := truncateError(verifyErr)
	_, _ = m.db.Exec(`UPDATE backups SET verification_status='failed', verified_at=?,
		verification_error=? WHERE id=? AND database_id=?`,
		m.currentTime().UTC().Format(time.RFC3339), message, backupID, dbID,
	)
	m.upsertAlert("critical", "database:"+dbID+":backup-integrity", fmt.Sprintf("数据库 %s 的备份 %s 完整性验证失败: %s", dbID, backupID, message))
	return verifyErr
}

// Drill restores a verified backup into an isolated disposable container.
func (m *Manager) Drill(dbID, backupID string) (resultErr error) {
	if !m.beginOperation(dbID) {
		return fmt.Errorf("another backup operation is running for database %s", dbID)
	}
	defer m.finishOperation(dbID)
	_, _ = m.db.Exec(`UPDATE backups SET drill_status='running', drill_error=''
		WHERE id=? AND database_id=?`, backupID, dbID)
	defer func() {
		checkedAt := m.currentTime().UTC().Format(time.RFC3339)
		if resultErr != nil {
			message := truncateError(resultErr)
			_, _ = m.db.Exec(`UPDATE backups SET drill_status='failed', drill_checked_at=?,
				drill_error=? WHERE id=? AND database_id=?`, checkedAt, message, backupID, dbID)
			m.upsertAlert("critical", "database:"+dbID+":backup-drill", fmt.Sprintf("数据库 %s 的备份 %s 恢复演练失败: %s", dbID, backupID, message))
			return
		}
		_, _ = m.db.Exec(`UPDATE backups SET drill_status='passed', drill_checked_at=?,
			drill_error='' WHERE id=? AND database_id=?`, checkedAt, backupID, dbID)
		m.resolveAlert("database:" + dbID + ":backup-drill")
	}()

	if err := m.Verify(dbID, backupID); err != nil {
		return fmt.Errorf("verify before recovery drill: %w", err)
	}
	var dbType, dbVersion, filePath string
	if err := m.db.QueryRow(`SELECT databases.db_type, databases.db_version, backups.file_path
		FROM backups JOIN databases ON databases.id=backups.database_id
		WHERE backups.id=? AND backups.database_id=?`, backupID, dbID).Scan(&dbType, &dbVersion, &filePath); err != nil {
		return fmt.Errorf("load recovery drill configuration: %w", err)
	}
	name := fmt.Sprintf("homeserv_backup_drill_%d", backupSequence.Add(1))
	runArgs, err := drillRunArgs(dbType, dbVersion, name)
	if err != nil {
		return err
	}
	defer func() {
		if _, cleanupErr := m.runtime.RunArgsWithTimeout(30*time.Second, "nerdctl", "rm", "-f", name); cleanupErr != nil && resultErr == nil {
			resultErr = fmt.Errorf("clean up recovery drill container: %w", cleanupErr)
		}
	}()
	if _, err := m.runtime.RunArgsWithTimeout(drillTimeout, "nerdctl", runArgs...); err != nil {
		return fmt.Errorf("start recovery drill container: %w", err)
	}
	if err := m.waitForDrillReady(dbType, name); err != nil {
		return err
	}
	if err := m.restoreDrillBackup(dbType, name, filePath); err != nil {
		return err
	}
	if err := m.checkDrillResult(dbType, name); err != nil {
		return err
	}
	return nil
}

func drillRunArgs(dbType, dbVersion, name string) ([]string, error) {
	var image string
	args := []string{"run", "-d", "--name", name, "--network", "homeserv_internal"}
	switch dbType {
	case "mysql":
		image = "mysql:" + dbVersion
		args = append(args, "-e", "MYSQL_ROOT_PASSWORD=homeserv-drill", image)
	case "postgresql":
		image = "postgres:" + dbVersion
		args = append(args, "-e", "POSTGRES_PASSWORD=homeserv-drill", image)
	case "redis":
		image = "redis:" + dbVersion
		args = append(args, image, "redis-server", "--appendonly", "no")
	case "mongodb":
		image = "mongo:" + dbVersion
		args = append(args, image)
	default:
		return nil, fmt.Errorf("unsupported database type: %s", dbType)
	}
	return args, nil
}

func (m *Manager) waitForDrillReady(dbType, name string) error {
	var args []string
	switch dbType {
	case "mysql":
		args = []string{"exec", name, "mysqladmin", "ping", "-uroot", "-phomeserv-drill", "--silent"}
	case "postgresql":
		args = []string{"exec", name, "pg_isready", "-U", "postgres"}
	case "redis":
		args = []string{"exec", name, "redis-cli", "ping"}
	case "mongodb":
		args = []string{"exec", name, "mongosh", "--quiet", "--eval", "quit(db.adminCommand({ping:1}).ok ? 0 : 1)"}
	}
	for attempt := 0; attempt < 30; attempt++ {
		if _, err := m.runtime.RunArgsWithTimeout(10*time.Second, "nerdctl", args...); err == nil {
			return nil
		}
		m.sleep(time.Second)
	}
	return fmt.Errorf("recovery drill container did not become ready")
}

func (m *Manager) restoreDrillBackup(dbType, name, filePath string) error {
	if dbType == "redis" {
		if _, err := m.runtime.RunArgsWithTimeout(time.Minute, "nerdctl", "stop", name); err != nil {
			return fmt.Errorf("stop Redis drill container: %w", err)
		}
		if _, err := m.runtime.RunArgsWithTimeout(time.Minute, "nerdctl", "cp", filePath, name+":/data/dump.rdb"); err != nil {
			return fmt.Errorf("copy Redis backup into drill container: %w", err)
		}
		if _, err := m.runtime.RunArgsWithTimeout(time.Minute, "nerdctl", "start", name); err != nil {
			return fmt.Errorf("restart Redis drill container: %w", err)
		}
		return m.waitForDrillReady(dbType, name)
	}
	if _, err := m.runtime.RunArgsWithTimeout(time.Minute, "nerdctl", "cp", filePath, name+":/tmp/homeserv-backup"); err != nil {
		return fmt.Errorf("copy backup into drill container: %w", err)
	}
	var args []string
	switch dbType {
	case "mysql":
		args = []string{"exec", name, "sh", "-c", `exec mysql -uroot -p"$MYSQL_ROOT_PASSWORD" < /tmp/homeserv-backup`}
	case "postgresql":
		args = []string{"exec", name, "sh", "-c", `exec env PGPASSWORD="$POSTGRES_PASSWORD" psql -U postgres -d postgres -v ON_ERROR_STOP=1 < /tmp/homeserv-backup`}
	case "mongodb":
		args = []string{"exec", name, "mongorestore", "--archive=/tmp/homeserv-backup", "--drop"}
	}
	if _, err := m.runtime.RunArgsWithTimeout(drillTimeout, "nerdctl", args...); err != nil {
		return fmt.Errorf("restore backup in drill container: %w", err)
	}
	return nil
}

func (m *Manager) checkDrillResult(dbType, name string) error {
	var args []string
	switch dbType {
	case "mysql":
		args = []string{"exec", name, "mysql", "-uroot", "-phomeserv-drill", "-e", "SHOW DATABASES;"}
	case "postgresql":
		args = []string{"exec", name, "psql", "-U", "postgres", "-d", "postgres", "-c", "SELECT 1;"}
	case "redis":
		args = []string{"exec", name, "redis-cli", "ping"}
	case "mongodb":
		args = []string{"exec", name, "mongosh", "--quiet", "--eval", "quit(db.adminCommand({ping:1}).ok ? 0 : 1)"}
	}
	if _, err := m.runtime.RunArgsWithTimeout(time.Minute, "nerdctl", args...); err != nil {
		return fmt.Errorf("validate restored drill database: %w", err)
	}
	return nil
}

// Restore verifies and then restores a database from a backup.
func (m *Manager) Restore(dbID, backupID string) error {
	if !m.beginOperation(dbID) {
		return fmt.Errorf("another backup operation is running for database %s", dbID)
	}
	defer m.finishOperation(dbID)
	if err := m.Verify(dbID, backupID); err != nil {
		return fmt.Errorf("backup integrity check failed: %w", err)
	}
	var dbType, containerID, filePath string
	if err := m.db.QueryRow(`SELECT databases.db_type, databases.container_id, backups.file_path
		FROM backups JOIN databases ON databases.id=backups.database_id
		WHERE backups.id=? AND backups.database_id=?`, backupID, dbID).Scan(&dbType, &containerID, &filePath); err != nil {
		return fmt.Errorf("backup not found: %w", err)
	}

	if dbType == "redis" {
		return m.restoreRedis(containerID, filePath)
	}
	var command string
	switch dbType {
	case "mysql":
		command = fmt.Sprintf("cat %s | nerdctl exec -i %s sh -c 'exec mysql -uroot -p\"$MYSQL_ROOT_PASSWORD\"'", shellQuote(filePath), shellQuote(containerID))
	case "postgresql":
		command = fmt.Sprintf("cat %s | nerdctl exec -i %s sh -c 'exec env PGPASSWORD=\"$POSTGRES_PASSWORD\" psql -v ON_ERROR_STOP=1 -U postgres -d postgres'", shellQuote(filePath), shellQuote(containerID))
	case "mongodb":
		command = fmt.Sprintf("cat %s | nerdctl exec -i %s sh -c 'exec mongorestore --username \"$MONGO_INITDB_ROOT_USERNAME\" --password \"$MONGO_INITDB_ROOT_PASSWORD\" --authenticationDatabase admin --archive --drop'", shellQuote(filePath), shellQuote(containerID))
	default:
		return fmt.Errorf("unsupported database type: %s", dbType)
	}
	if _, err := m.runtime.RunWithTimeout(backupTimeout, command); err != nil {
		return fmt.Errorf("restore command failed: %w", err)
	}
	return nil
}

func (m *Manager) restoreRedis(containerID, filePath string) (resultErr error) {
	if _, err := m.runtime.RunArgsWithTimeout(time.Minute, "nerdctl", "stop", containerID); err != nil {
		return fmt.Errorf("stop Redis before restore: %w", err)
	}
	restarted := false
	defer func() {
		if restarted {
			return
		}
		if _, restartErr := m.runtime.RunArgsWithTimeout(time.Minute, "nerdctl", "start", containerID); restartErr != nil {
			if resultErr == nil {
				resultErr = fmt.Errorf("restart Redis after restore: %w", restartErr)
			} else {
				resultErr = fmt.Errorf("%w; restart Redis after failed restore: %v", resultErr, restartErr)
			}
		}
	}()
	if _, err := m.runtime.RunArgsWithTimeout(time.Minute, "nerdctl", "cp", filePath, containerID+":/data/dump.rdb"); err != nil {
		return fmt.Errorf("copy Redis backup: %w", err)
	}
	if _, err := m.runtime.RunArgsWithTimeout(time.Minute, "nerdctl", "start", containerID); err != nil {
		return fmt.Errorf("restart Redis after restore: %w", err)
	}
	restarted = true
	return nil
}

// ListBackups returns all backups for a database.
func (m *Manager) ListBackups(dbID string) ([]map[string]any, error) {
	rows, err := m.db.Query(`SELECT id, database_id, file_path, file_size_mb, status,
		checksum_sha256, verification_status, COALESCE(verified_at, ''), verification_error,
		drill_status, COALESCE(drill_checked_at, ''), drill_error, created_at
		FROM backups WHERE database_id = ? ORDER BY created_at DESC, id DESC`, dbID)
	if err != nil {
		return []map[string]any{}, err
	}
	defer rows.Close()

	backups := make([]map[string]any, 0)
	for rows.Next() {
		var id, databaseID, filePath, status, checksum, verificationStatus, verifiedAt string
		var verificationError, drillStatus, drillCheckedAt, drillError, createdAt string
		var sizeMB float64
		if err := rows.Scan(
			&id, &databaseID, &filePath, &sizeMB, &status, &checksum,
			&verificationStatus, &verifiedAt, &verificationError, &drillStatus,
			&drillCheckedAt, &drillError, &createdAt,
		); err != nil {
			return nil, err
		}
		backups = append(backups, map[string]any{
			"id": id, "database_id": databaseID, "file_path": filePath,
			"file_size_mb": sizeMB, "status": status, "checksum_sha256": checksum,
			"verification_status": verificationStatus, "verified_at": verifiedAt,
			"verification_error": verificationError, "drill_status": drillStatus,
			"drill_checked_at": drillCheckedAt, "drill_error": drillError,
			"created_at": createdAt,
		})
	}
	return backups, rows.Err()
}

// DeleteBackup removes a backup file and record while no operation is active.
func (m *Manager) DeleteBackup(backupID string) error {
	var databaseID, filePath string
	if err := m.db.QueryRow("SELECT database_id, file_path FROM backups WHERE id = ?", backupID).Scan(&databaseID, &filePath); err != nil {
		return err
	}
	if !m.beginOperation(databaseID) {
		return fmt.Errorf("another backup operation is running for database %s", databaseID)
	}
	defer m.finishOperation(databaseID)
	if filePath != "" {
		if _, err := m.runtime.RunArgs("rm", "-f", filePath); err != nil {
			return err
		}
	}
	_, err := m.db.Exec("DELETE FROM backups WHERE id = ?", backupID)
	return err
}

func (m *Manager) recordFailedBackup(backupID, dbID, filePath, message string) {
	_, _ = m.db.Exec(`INSERT INTO backups
		(id, database_id, file_path, file_size_mb, status, verification_status, verification_error)
		VALUES (?, ?, ?, 0, 'failed', 'failed', ?)`, backupID, dbID, filePath, truncateText(message, 1024))
}

// cleanOldBackups removes backups older than the retention period.
func (m *Manager) cleanOldBackups(dbID string) {
	var retention int
	_ = m.db.QueryRow("SELECT backup_retention FROM databases WHERE id = ?", dbID).Scan(&retention)
	if retention <= 0 {
		retention = 7
	}
	cutoff := m.currentTime().AddDate(0, 0, -retention).Format("2006-01-02 15:04:05")
	rows, err := m.db.Query("SELECT id, file_path FROM backups WHERE database_id = ? AND created_at < ?", dbID, cutoff)
	if err != nil {
		return
	}
	type staleBackup struct{ id, filePath string }
	stale := make([]staleBackup, 0)
	for rows.Next() {
		var item staleBackup
		if err := rows.Scan(&item.id, &item.filePath); err != nil {
			rows.Close()
			return
		}
		stale = append(stale, item)
	}
	rows.Close()
	for _, item := range stale {
		if item.filePath != "" {
			_, _ = m.runtime.RunArgs("rm", "-f", item.filePath)
		}
		_, _ = m.db.Exec("DELETE FROM backups WHERE id = ?", item.id)
	}
}

func ValidateCron(expression string) error {
	expression = strings.TrimSpace(expression)
	if expression == "" {
		expression = DefaultBackupCron
	}
	if _, err := cron.ParseStandard(expression); err != nil {
		return fmt.Errorf("invalid backup cron: %w", err)
	}
	return nil
}

// StartAutoBackup loads persisted schedules and starts the cron runner.
func (m *Manager) StartAutoBackup() error {
	return m.ReloadAutoBackup()
}

// ReloadAutoBackup atomically replaces the current scheduler after a config change.
func (m *Manager) ReloadAutoBackup() error {
	rows, err := m.db.Query(`SELECT id, backup_cron FROM databases
		WHERE backup_enabled = 1 AND status = 'running' AND container_id != ''`)
	if err != nil {
		return fmt.Errorf("load backup schedules: %w", err)
	}
	type schedule struct {
		databaseID string
		expression string
	}
	schedules := make([]schedule, 0)
	for rows.Next() {
		var item schedule
		if err := rows.Scan(&item.databaseID, &item.expression); err != nil {
			rows.Close()
			return fmt.Errorf("scan backup schedule: %w", err)
		}
		item.expression = strings.TrimSpace(item.expression)
		if item.expression == "" {
			item.expression = DefaultBackupCron
		}
		if err := ValidateCron(item.expression); err != nil {
			rows.Close()
			return fmt.Errorf("database %s: %w", item.databaseID, err)
		}
		schedules = append(schedules, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("load backup schedules: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close backup schedules: %w", err)
	}

	next := cron.New(cron.WithLocation(time.Local))
	for _, item := range schedules {
		databaseID := item.databaseID
		if _, err := next.AddFunc(item.expression, func() { _ = m.Backup(databaseID) }); err != nil {
			return fmt.Errorf("register backup schedule for %s: %w", databaseID, err)
		}
	}
	m.scheduleMu.Lock()
	previous := m.scheduler
	m.scheduler = next
	m.scheduleMu.Unlock()
	if previous != nil {
		previous.Stop()
	}
	next.Start()
	return nil
}

func (m *Manager) StopAutoBackup() {
	m.scheduleMu.Lock()
	current := m.scheduler
	m.scheduler = nil
	m.scheduleMu.Unlock()
	if current != nil {
		<-current.Stop().Done()
	}
}

func (m *Manager) beginOperation(databaseID string) bool {
	m.runningMu.Lock()
	defer m.runningMu.Unlock()
	if _, exists := m.running[databaseID]; exists {
		return false
	}
	m.running[databaseID] = struct{}{}
	return true
}

func (m *Manager) finishOperation(databaseID string) {
	m.runningMu.Lock()
	delete(m.running, databaseID)
	m.runningMu.Unlock()
}

func (m *Manager) upsertAlert(level, fingerprint, message string) {
	result, err := m.db.Exec(`UPDATE alerts SET level=?, message=?, created_at=datetime('now')
		WHERE fingerprint=? AND resolved=0`, level, message, fingerprint)
	if err == nil {
		if affected, _ := result.RowsAffected(); affected > 0 {
			return
		}
	}
	id := fmt.Sprintf("%d-backup-%d", time.Now().UnixNano(), backupSequence.Add(1))
	_, _ = m.db.Exec(`INSERT OR IGNORE INTO alerts
		(id, service_id, level, message, fingerprint) VALUES (?, NULL, ?, ?, ?)`,
		id, level, message, fingerprint,
	)
}

func (m *Manager) resolveAlert(fingerprint string) {
	_, _ = m.db.Exec("UPDATE alerts SET resolved=1 WHERE fingerprint=? AND resolved=0", fingerprint)
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

func truncateError(err error) string {
	if err == nil {
		return ""
	}
	return truncateText(err.Error(), 1024)
}

func truncateText(value string, max int) string {
	if len(value) <= max {
		return value
	}
	return value[:max]
}

func (m *Manager) currentTime() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}
