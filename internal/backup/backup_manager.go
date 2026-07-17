package backup

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/wsl"
)

// Manager handles database backup and restore operations.
type Manager struct {
	wsl *wsl.Manager
	db  *database.DB
}

func NewManager(w *wsl.Manager, db *database.DB) *Manager {
	return &Manager{wsl: w, db: db}
}

// Backup creates a backup of the specified database.
func (m *Manager) Backup(dbID string) error {
	var dbType, containerID string
	err := m.db.QueryRow("SELECT db_type, container_id FROM databases WHERE id = ?", dbID).
		Scan(&dbType, &containerID)
	if err != nil {
		return fmt.Errorf("database not found: %w", err)
	}
	if containerID == "" {
		return fmt.Errorf("database has no container")
	}

	backupID := fmt.Sprintf("%d", time.Now().UnixNano())
	backupDir := "/var/lib/homeserv/backups"
	timestamp := time.Now().Format("20060102_150405")
	fileName := fmt.Sprintf("%s_%s_%s", dbType, dbID, timestamp)
	backupPath := fmt.Sprintf("%s/%s", backupDir, fileName)

	m.wsl.RunArgs("mkdir", "-p", backupDir)

	var cmd, actualPath string
	switch dbType {
	case "mysql":
		actualPath = backupPath + ".sql"
		cmd = fmt.Sprintf("nerdctl exec %s sh -c 'exec mysqldump -uroot -p\"$MYSQL_ROOT_PASSWORD\" --all-databases' > %s",
			containerID, actualPath)
	case "postgresql":
		actualPath = backupPath + ".sql"
		cmd = fmt.Sprintf("nerdctl exec %s sh -c 'exec env PGPASSWORD=\"$POSTGRES_PASSWORD\" pg_dumpall -U postgres' > %s",
			containerID, actualPath)
	case "redis":
		actualPath = backupPath + ".rdb"
		cmd = fmt.Sprintf("nerdctl exec %s sh -c 'redis-cli -a \"$REDIS_PASSWORD\" --no-auth-warning SAVE' && nerdctl cp %s:/data/dump.rdb %s",
			containerID, containerID, actualPath)
	case "mongodb":
		actualPath = backupPath + ".archive"
		cmd = fmt.Sprintf("nerdctl exec %s sh -c 'exec mongodump --username \"$MONGO_INITDB_ROOT_USERNAME\" --password \"$MONGO_INITDB_ROOT_PASSWORD\" --authenticationDatabase admin --archive --quiet' > %s",
			containerID, actualPath)
	default:
		return fmt.Errorf("unsupported database type: %s", dbType)
	}

	_, err = m.wsl.RunWithTimeout(5*time.Minute, cmd)
	if err != nil {
		// Save failed status
		m.db.Exec("INSERT INTO backups (id, database_id, file_path, file_size_mb, status) VALUES (?, ?, ?, 0, 'failed')",
			backupID, dbID, actualPath)
		return fmt.Errorf("backup command failed: %w", err)
	}

	sizeOut, err := m.wsl.RunArgs("stat", "-c", "%s", actualPath)
	var sizeBytes int64
	if err != nil || strings.TrimSpace(sizeOut) == "" {
		return fmt.Errorf("backup file was not created")
	}
	if _, err := fmt.Sscanf(strings.TrimSpace(sizeOut), "%d", &sizeBytes); err != nil || sizeBytes <= 0 {
		return fmt.Errorf("backup file is empty")
	}
	sizeMB := float64(sizeBytes) / (1024 * 1024)

	_, err = m.db.Exec("INSERT INTO backups (id, database_id, file_path, file_size_mb, status) VALUES (?, ?, ?, ?, 'success')",
		backupID, dbID, actualPath, sizeMB)
	if err != nil {
		return fmt.Errorf("save backup record: %w", err)
	}

	// Clean old backups beyond retention
	m.cleanOldBackups(dbID)

	return nil
}

// Restore restores a database from a backup.
func (m *Manager) Restore(dbID, backupID string) error {
	var dbType, containerID string
	var filePath string

	err := m.db.QueryRow("SELECT db_type, container_id FROM databases WHERE id = ?", dbID).
		Scan(&dbType, &containerID)
	if err != nil {
		return fmt.Errorf("database not found: %w", err)
	}

	err = m.db.QueryRow("SELECT file_path FROM backups WHERE id = ? AND database_id = ?", backupID, dbID).
		Scan(&filePath)
	if err != nil {
		return fmt.Errorf("backup not found: %w", err)
	}

	var cmd string
	switch dbType {
	case "mysql":
		cmd = fmt.Sprintf("cat %s | nerdctl exec -i %s sh -c 'exec mysql -uroot -p\"$MYSQL_ROOT_PASSWORD\"'", filePath, containerID)
	case "postgresql":
		cmd = fmt.Sprintf("cat %s | nerdctl exec -i %s sh -c 'exec env PGPASSWORD=\"$POSTGRES_PASSWORD\" psql -U postgres -d postgres'", filePath, containerID)
	case "redis":
		cmd = fmt.Sprintf("nerdctl stop %s && nerdctl cp %s %s:/data/dump.rdb && nerdctl start %s", containerID, filePath, containerID, containerID)
	case "mongodb":
		cmd = fmt.Sprintf("cat %s | nerdctl exec -i %s sh -c 'exec mongorestore --username \"$MONGO_INITDB_ROOT_USERNAME\" --password \"$MONGO_INITDB_ROOT_PASSWORD\" --authenticationDatabase admin --archive --drop'", filePath, containerID)
	default:
		return fmt.Errorf("unsupported database type: %s", dbType)
	}

	_, err = m.wsl.RunWithTimeout(5*time.Minute, cmd)
	if err != nil {
		return fmt.Errorf("restore command failed: %w", err)
	}

	return nil
}

// ListBackups returns all backups for a database.
func (m *Manager) ListBackups(dbID string) ([]map[string]any, error) {
	rows, err := m.db.Query("SELECT id, database_id, file_path, file_size_mb, status, created_at FROM backups WHERE database_id = ? ORDER BY created_at DESC", dbID)
	if err != nil {
		return []map[string]any{}, nil
	}
	defer rows.Close()

	var backups []map[string]any
	for rows.Next() {
		var id, dbID2, filePath, status, createdAt string
		var sizeMB float64
		rows.Scan(&id, &dbID2, &filePath, &sizeMB, &status, &createdAt)
		backups = append(backups, map[string]any{
			"id": id, "database_id": dbID2, "file_path": filePath,
			"file_size_mb": sizeMB, "status": status, "created_at": createdAt,
		})
	}
	if backups == nil {
		backups = []map[string]any{}
	}
	return backups, nil
}

// DeleteBackup removes a backup file and record.
func (m *Manager) DeleteBackup(backupID string) error {
	var filePath string
	err := m.db.QueryRow("SELECT file_path FROM backups WHERE id = ?", backupID).Scan(&filePath)
	if err == nil && filePath != "" {
		m.wsl.RunArgs("rm", "-f", filePath)
	}
	_, err = m.db.Exec("DELETE FROM backups WHERE id = ?", backupID)
	return err
}

// cleanOldBackups removes backups older than the retention period.
func (m *Manager) cleanOldBackups(dbID string) {
	var retention int
	m.db.QueryRow("SELECT backup_retention FROM databases WHERE id = ?", dbID).Scan(&retention)
	if retention <= 0 {
		retention = 7
	}

	cutoff := time.Now().AddDate(0, 0, -retention).Format("2006-01-02 15:04:05")
	rows, err := m.db.Query("SELECT id, file_path FROM backups WHERE database_id = ? AND created_at < ?", dbID, cutoff)
	if err != nil {
		return
	}
	defer rows.Close()

	for rows.Next() {
		var id, fp string
		rows.Scan(&id, &fp)
		if fp != "" {
			m.wsl.RunArgs("rm", "-f", fp)
		}
		m.db.Exec("DELETE FROM backups WHERE id = ?", id)
	}
}

// StartAutoBackup runs a scheduler that checks for databases with backup_enabled=1.
func (m *Manager) StartAutoBackup(interval time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			m.runAutoBackup()
		}
	}()
}

func (m *Manager) runAutoBackup() {
	rows, err := m.db.Query("SELECT id FROM databases WHERE backup_enabled = 1")
	if err != nil {
		return
	}
	defer rows.Close()

	for rows.Next() {
		var id string
		rows.Scan(&id)
		// Check if backup was done today
		today := time.Now().Format("2006-01-02")
		var count int
		m.db.QueryRow("SELECT COUNT(*) FROM backups WHERE database_id = ? AND created_at >= ?", id, today).Scan(&count)
		if count == 0 {
			m.Backup(id)
		}
	}
}

// Helper to get backup dir on Windows
func GetBackupDir() string {
	return filepath.Join(os.TempDir(), "homeserv-backups")
}
