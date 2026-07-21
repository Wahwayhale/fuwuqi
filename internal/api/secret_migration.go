package api

import (
	"fmt"

	"github.com/homeserv/homeserv/internal/securestore"
)

func (s *Server) migrateStoredSecrets() error {
	type secretUpdate struct {
		table string
		id    string
		value string
	}
	updates := make([]secretUpdate, 0)

	rows, err := s.db.Query("SELECT id, value FROM environment_variables WHERE is_secret = 1")
	if err != nil {
		return fmt.Errorf("list environment secrets: %w", err)
	}
	for rows.Next() {
		var id, value string
		if err := rows.Scan(&id, &value); err != nil {
			rows.Close()
			return fmt.Errorf("scan environment secret: %w", err)
		}
		if securestore.IsEncrypted(value) {
			continue
		}
		value, err = s.secrets.Encrypt("env", value)
		if err != nil {
			rows.Close()
			return fmt.Errorf("encrypt environment secret %s: %w", id, err)
		}
		updates = append(updates, secretUpdate{table: "environment_variables", id: id, value: value})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("list environment secrets: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close environment secrets: %w", err)
	}

	rows, err = s.db.Query("SELECT id, webhook_secret FROM services WHERE webhook_secret != ''")
	if err != nil {
		return fmt.Errorf("list webhook secrets: %w", err)
	}
	for rows.Next() {
		var id, value string
		if err := rows.Scan(&id, &value); err != nil {
			rows.Close()
			return fmt.Errorf("scan webhook secret: %w", err)
		}
		if securestore.IsEncrypted(value) {
			continue
		}
		value, err = s.secrets.Encrypt("webhook", value)
		if err != nil {
			rows.Close()
			return fmt.Errorf("encrypt webhook secret %s: %w", id, err)
		}
		updates = append(updates, secretUpdate{table: "services", id: id, value: value})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("list webhook secrets: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close webhook secrets: %w", err)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin secret migration: %w", err)
	}
	defer tx.Rollback()
	for _, item := range updates {
		var query string
		switch item.table {
		case "environment_variables":
			query = "UPDATE environment_variables SET value = ? WHERE id = ?"
		case "services":
			query = "UPDATE services SET webhook_secret = ? WHERE id = ?"
		default:
			return fmt.Errorf("unsupported secret migration table %s", item.table)
		}
		if _, err := tx.Exec(query, item.value, item.id); err != nil {
			return fmt.Errorf("update %s secret %s: %w", item.table, item.id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit secret migration: %w", err)
	}
	return s.deploy.ProtectStoredRevisionSecrets()
}
