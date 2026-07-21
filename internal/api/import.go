package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/homeserv/homeserv/internal/backup"
	"github.com/homeserv/homeserv/internal/healthcheck"
)

const maxImportBytes = 16 << 20

var importIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

type importPayload struct {
	Version    string           `json:"version"`
	ExportedAt string           `json:"exported_at,omitempty"`
	Services   []importService  `json:"services"`
	Databases  []importDatabase `json:"databases"`
	EnvVars    []importEnvVar   `json:"environment_variables"`
	Endpoints  []importEndpoint `json:"endpoints"`
}

type importService struct {
	ID                          string  `json:"id"`
	Name                        string  `json:"name"`
	ProjectType                 string  `json:"project_type"`
	RuntimeVersion              string  `json:"runtime_version"`
	Port                        int     `json:"port"`
	MemoryLimitMB               int     `json:"memory_limit_mb"`
	DiskLimitGB                 int     `json:"disk_limit_gb"`
	CPULimit                    float64 `json:"cpu_limit"`
	ProjectSource               string  `json:"project_source"`
	ProjectPath                 string  `json:"project_path"`
	GitURL                      string  `json:"git_url"`
	GitBranch                   string  `json:"git_branch"`
	HealthCheckType             string  `json:"health_check_type"`
	HealthCheckPath             string  `json:"health_check_path"`
	HealthCheckExpectedStatus   int     `json:"health_check_expected_status"`
	HealthCheckTimeoutSeconds   int     `json:"health_check_timeout_seconds"`
	HealthCheckIntervalSeconds  int     `json:"health_check_interval_seconds"`
	HealthCheckFailureThreshold int     `json:"health_check_failure_threshold"`
}

type importDatabase struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	DBType          string     `json:"db_type"`
	DBVersion       string     `json:"db_version"`
	InternalPort    int        `json:"internal_port"`
	DiskLimitGB     int        `json:"disk_limit_gb"`
	BackupEnabled   importBool `json:"backup_enabled"`
	BackupCron      string     `json:"backup_cron"`
	BackupRetention int        `json:"backup_retention"`
}

type importEnvVar struct {
	ID        string     `json:"id"`
	ServiceID string     `json:"service_id"`
	Key       string     `json:"key"`
	Value     string     `json:"value"`
	IsSecret  importBool `json:"is_secret"`
}

type importEndpoint struct {
	ID         string `json:"id"`
	ServiceID  string `json:"service_id"`
	Domain     string `json:"domain"`
	DomainType string `json:"domain_type"`
	TunnelType string `json:"tunnel_type"`
}

type importBool bool

func (b *importBool) UnmarshalJSON(raw []byte) error {
	var value bool
	if err := json.Unmarshal(raw, &value); err == nil {
		*b = importBool(value)
		return nil
	}
	var number int
	if err := json.Unmarshal(raw, &number); err != nil || (number != 0 && number != 1) {
		return fmt.Errorf("must be a boolean or 0/1")
	}
	*b = importBool(number == 1)
	return nil
}

func (s *Server) importData(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxImportBytes)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	var data importPayload
	if err := decoder.Decode(&data); err != nil {
		fail(c, http.StatusBadRequest, "invalid import data: "+err.Error())
		return
	}
	if err := ensureJSONEOF(decoder); err != nil {
		fail(c, http.StatusBadRequest, "invalid import data: "+err.Error())
		return
	}
	if err := validateImportPayload(&data); err != nil {
		fail(c, http.StatusBadRequest, "import validation failed: "+err.Error())
		return
	}

	tx, err := s.db.BeginTx(c.Request.Context(), nil)
	if err != nil {
		fail(c, http.StatusInternalServerError, "begin import transaction failed")
		return
	}
	defer tx.Rollback()
	stats := gin.H{"services": 0, "databases": 0, "env_vars": 0, "endpoints": 0}

	for index := range data.Services {
		item := &data.Services[index]
		if item.ID == "" {
			item.ID = generateID()
		}
		result, err := tx.Exec(`INSERT OR IGNORE INTO services
			(id, name, project_type, runtime_version, status, port, memory_limit_mb, disk_limit_gb,
			cpu_limit, project_source, project_path, git_url, git_branch, health_check_type,
			health_check_path, health_check_expected_status, health_check_timeout_seconds,
			health_check_interval_seconds, health_check_failure_threshold)
			VALUES (?, ?, ?, ?, 'stopped', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			item.ID, item.Name, item.ProjectType, item.RuntimeVersion, item.Port,
			item.MemoryLimitMB, item.DiskLimitGB, item.CPULimit, item.ProjectSource,
			item.ProjectPath, item.GitURL, item.GitBranch, item.HealthCheckType,
			item.HealthCheckPath, item.HealthCheckExpectedStatus, item.HealthCheckTimeoutSeconds,
			item.HealthCheckIntervalSeconds, item.HealthCheckFailureThreshold,
		)
		if err != nil {
			fail(c, http.StatusConflict, fmt.Sprintf("import service %q failed: %v", item.Name, err))
			return
		}
		if inserted, _ := result.RowsAffected(); inserted > 0 {
			stats["services"] = stats["services"].(int) + 1
		}
	}

	for index := range data.Databases {
		item := &data.Databases[index]
		if item.ID == "" {
			item.ID = generateID()
		}
		result, err := tx.Exec(`INSERT OR IGNORE INTO databases
			(id, name, db_type, db_version, internal_host, internal_port, disk_limit_gb,
			volume_path, password_hash, backup_enabled, backup_cron, backup_retention, status)
			VALUES (?, ?, ?, ?, ?, ?, ?, '', '', ?, ?, ?, 'stopped')`,
			item.ID, item.Name, item.DBType, item.DBVersion, "imported_"+item.ID,
			item.InternalPort, item.DiskLimitGB, boolToInt(bool(item.BackupEnabled)),
			item.BackupCron, item.BackupRetention,
		)
		if err != nil {
			fail(c, http.StatusConflict, fmt.Sprintf("import database %q failed: %v", item.Name, err))
			return
		}
		if inserted, _ := result.RowsAffected(); inserted > 0 {
			stats["databases"] = stats["databases"].(int) + 1
		}
	}

	for index := range data.EnvVars {
		item := &data.EnvVars[index]
		if item.Value == maskedSecretExportValue {
			continue
		}
		if item.ID == "" {
			item.ID = generateID()
		}
		if exists, err := importServiceExists(tx, item.ServiceID); err != nil || !exists {
			fail(c, http.StatusBadRequest, fmt.Sprintf("environment variable %q references an unknown service", item.Key))
			return
		}
		storedValue := item.Value
		if bool(item.IsSecret) {
			storedValue, err = s.secrets.Encrypt("env", item.Value)
			if err != nil {
				fail(c, http.StatusInternalServerError, "encrypt imported environment variable failed")
				return
			}
		}
		result, err := tx.Exec(`INSERT OR IGNORE INTO environment_variables
			(id, service_id, key, value, is_secret) VALUES (?, ?, ?, ?, ?)`,
			item.ID, item.ServiceID, item.Key, storedValue, boolToInt(bool(item.IsSecret)),
		)
		if err != nil {
			fail(c, http.StatusConflict, fmt.Sprintf("import environment variable %q failed: %v", item.Key, err))
			return
		}
		if inserted, _ := result.RowsAffected(); inserted > 0 {
			stats["env_vars"] = stats["env_vars"].(int) + 1
		}
	}

	for index := range data.Endpoints {
		item := &data.Endpoints[index]
		if item.ID == "" {
			item.ID = generateID()
		}
		if exists, err := importServiceExists(tx, item.ServiceID); err != nil || !exists {
			fail(c, http.StatusBadRequest, fmt.Sprintf("endpoint %q references an unknown service", item.Domain))
			return
		}
		result, err := tx.Exec(`INSERT OR IGNORE INTO endpoints
			(id, service_id, domain, domain_type, tunnel_type, ssl_status)
			VALUES (?, ?, ?, ?, ?, 'pending')`,
			item.ID, item.ServiceID, item.Domain, item.DomainType, item.TunnelType,
		)
		if err != nil {
			fail(c, http.StatusConflict, fmt.Sprintf("import endpoint %q failed: %v", item.Domain, err))
			return
		}
		if inserted, _ := result.RowsAffected(); inserted > 0 {
			stats["endpoints"] = stats["endpoints"].(int) + 1
		}
	}

	if err := tx.Commit(); err != nil {
		fail(c, http.StatusInternalServerError, "commit import failed: "+err.Error())
		return
	}
	_ = s.backup.ReloadAutoBackup()
	ok(c, stats)
}

func validateImportPayload(data *importPayload) error {
	seenServiceIDs := make(map[string]struct{}, len(data.Services))
	seenServiceNames := make(map[string]struct{}, len(data.Services))
	for index := range data.Services {
		item := &data.Services[index]
		item.Name = strings.TrimSpace(item.Name)
		item.ProjectType = strings.TrimSpace(item.ProjectType)
		item.RuntimeVersion = strings.TrimSpace(item.RuntimeVersion)
		item.ProjectSource = strings.TrimSpace(item.ProjectSource)
		item.ProjectPath = strings.TrimSpace(item.ProjectPath)
		item.GitURL = strings.TrimSpace(item.GitURL)
		item.GitBranch = strings.TrimSpace(item.GitBranch)
		if err := validateImportID(item.ID); err != nil {
			return fmt.Errorf("service %d: %w", index+1, err)
		}
		if err := validateServiceName(item.Name); err != nil {
			return fmt.Errorf("service %d: %w", index+1, err)
		}
		if err := validateProjectType(item.ProjectType); err != nil {
			return fmt.Errorf("service %q: %w", item.Name, err)
		}
		if err := validateRuntimeVersion(item.RuntimeVersion); err != nil {
			return fmt.Errorf("service %q: %w", item.Name, err)
		}
		if err := validatePort(item.Port); err != nil {
			return fmt.Errorf("service %q: %w", item.Name, err)
		}
		if err := validateServiceResources(item.MemoryLimitMB, item.DiskLimitGB, item.CPULimit); err != nil {
			return fmt.Errorf("service %q: %w", item.Name, err)
		}
		health := healthcheck.Normalize(healthcheck.Config{
			Type:             item.HealthCheckType,
			Path:             item.HealthCheckPath,
			ExpectedStatus:   item.HealthCheckExpectedStatus,
			TimeoutSeconds:   item.HealthCheckTimeoutSeconds,
			IntervalSeconds:  item.HealthCheckIntervalSeconds,
			FailureThreshold: item.HealthCheckFailureThreshold,
		})
		if err := healthcheck.Validate(health); err != nil {
			return fmt.Errorf("service %q: %w", item.Name, err)
		}
		item.HealthCheckType = health.Type
		item.HealthCheckPath = health.Path
		item.HealthCheckExpectedStatus = health.ExpectedStatus
		item.HealthCheckTimeoutSeconds = health.TimeoutSeconds
		item.HealthCheckIntervalSeconds = health.IntervalSeconds
		item.HealthCheckFailureThreshold = health.FailureThreshold
		if item.ProjectSource != "upload" && item.ProjectSource != "git" {
			return fmt.Errorf("service %q: project source must be upload or git", item.Name)
		}
		if item.ProjectPath == "" || strings.ContainsAny(item.ProjectPath, "\x00\r\n") {
			return fmt.Errorf("service %q: invalid project path", item.Name)
		}
		if item.ProjectSource == "git" {
			if err := validateGitURL(item.GitURL); err != nil {
				return fmt.Errorf("service %q: %w", item.Name, err)
			}
			if err := validateGitBranch(item.GitBranch); err != nil {
				return fmt.Errorf("service %q: %w", item.Name, err)
			}
		}
		if item.ID != "" {
			if _, duplicate := seenServiceIDs[item.ID]; duplicate {
				return fmt.Errorf("duplicate service id %q", item.ID)
			}
			seenServiceIDs[item.ID] = struct{}{}
		}
		if _, duplicate := seenServiceNames[item.Name]; duplicate {
			return fmt.Errorf("duplicate service name %q", item.Name)
		}
		seenServiceNames[item.Name] = struct{}{}
	}

	allowedDBTypes := map[string]bool{"mysql": true, "postgresql": true, "redis": true, "mongodb": true}
	seenDatabaseIDs := make(map[string]struct{}, len(data.Databases))
	seenDatabaseNames := make(map[string]struct{}, len(data.Databases))
	for index := range data.Databases {
		item := &data.Databases[index]
		item.Name = strings.TrimSpace(item.Name)
		item.DBType = strings.TrimSpace(item.DBType)
		item.DBVersion = strings.TrimSpace(item.DBVersion)
		item.BackupCron = strings.TrimSpace(item.BackupCron)
		if err := validateImportID(item.ID); err != nil {
			return fmt.Errorf("database %d: %w", index+1, err)
		}
		if err := validateServiceName(item.Name); err != nil {
			return fmt.Errorf("database %d: invalid database name", index+1)
		}
		if !allowedDBTypes[item.DBType] {
			return fmt.Errorf("database %q: unsupported database type", item.Name)
		}
		if err := validateRuntimeVersion(item.DBVersion); err != nil {
			return fmt.Errorf("database %q: %w", item.Name, err)
		}
		if err := validatePort(item.InternalPort); err != nil {
			return fmt.Errorf("database %q: %w", item.Name, err)
		}
		if item.DiskLimitGB < 1 || item.DiskLimitGB > 1024 {
			return fmt.Errorf("database %q: invalid disk limit", item.Name)
		}
		if item.BackupRetention == 0 {
			item.BackupRetention = 7
		}
		if item.BackupRetention < 1 || item.BackupRetention > 3650 {
			return fmt.Errorf("database %q: invalid backup retention", item.Name)
		}
		if err := backup.ValidateCron(item.BackupCron); err != nil {
			return fmt.Errorf("database %q: %w", item.Name, err)
		}
		if item.ID != "" {
			if _, duplicate := seenDatabaseIDs[item.ID]; duplicate {
				return fmt.Errorf("duplicate database id %q", item.ID)
			}
			seenDatabaseIDs[item.ID] = struct{}{}
		}
		if _, duplicate := seenDatabaseNames[item.Name]; duplicate {
			return fmt.Errorf("duplicate database name %q", item.Name)
		}
		seenDatabaseNames[item.Name] = struct{}{}
	}

	seenEnvIDs := make(map[string]struct{}, len(data.EnvVars))
	seenEnvKeys := make(map[string]struct{}, len(data.EnvVars))
	for index := range data.EnvVars {
		item := &data.EnvVars[index]
		if err := validateImportID(item.ID); err != nil {
			return fmt.Errorf("environment variable %d: %w", index+1, err)
		}
		if err := validateImportID(item.ServiceID); err != nil {
			return fmt.Errorf("environment variable %d: invalid service id", index+1)
		}
		if err := validateEnvKey(item.Key); err != nil {
			return fmt.Errorf("environment variable %d: %w", index+1, err)
		}
		if len(item.Value) > 1<<20 || strings.ContainsRune(item.Value, '\x00') {
			return fmt.Errorf("environment variable %q: invalid value", item.Key)
		}
		if item.ID != "" {
			if _, duplicate := seenEnvIDs[item.ID]; duplicate {
				return fmt.Errorf("duplicate environment variable id %q", item.ID)
			}
			seenEnvIDs[item.ID] = struct{}{}
		}
		key := item.ServiceID + "\x00" + item.Key
		if _, duplicate := seenEnvKeys[key]; duplicate {
			return fmt.Errorf("duplicate environment variable %q for service %q", item.Key, item.ServiceID)
		}
		seenEnvKeys[key] = struct{}{}
	}

	seenEndpointIDs := make(map[string]struct{}, len(data.Endpoints))
	seenDomains := make(map[string]struct{}, len(data.Endpoints))
	for index := range data.Endpoints {
		item := &data.Endpoints[index]
		item.Domain = strings.ToLower(strings.TrimSpace(item.Domain))
		item.DomainType = strings.TrimSpace(item.DomainType)
		item.TunnelType = strings.TrimSpace(item.TunnelType)
		if err := validateImportID(item.ID); err != nil {
			return fmt.Errorf("endpoint %d: %w", index+1, err)
		}
		if err := validateImportID(item.ServiceID); err != nil {
			return fmt.Errorf("endpoint %d: invalid service id", index+1)
		}
		if err := validateHostname(item.Domain); err != nil {
			return fmt.Errorf("endpoint %d: %w", index+1, err)
		}
		if !validImportEnum(item.DomainType, "custom", "system") {
			return fmt.Errorf("endpoint %q: invalid domain type", item.Domain)
		}
		if !validImportEnum(item.TunnelType, "cloudflare", "frp", "ipv6", "none") {
			return fmt.Errorf("endpoint %q: invalid tunnel type", item.Domain)
		}
		if item.ID != "" {
			if _, duplicate := seenEndpointIDs[item.ID]; duplicate {
				return fmt.Errorf("duplicate endpoint id %q", item.ID)
			}
			seenEndpointIDs[item.ID] = struct{}{}
		}
		if _, duplicate := seenDomains[item.Domain]; duplicate {
			return fmt.Errorf("duplicate endpoint domain %q", item.Domain)
		}
		seenDomains[item.Domain] = struct{}{}
	}
	return nil
}

func validateImportID(id string) error {
	if id != "" && !importIDPattern.MatchString(id) {
		return fmt.Errorf("invalid id %q", id)
	}
	return nil
}

func validImportEnum(value string, allowed ...string) bool {
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}

func importServiceExists(tx *sql.Tx, serviceID string) (bool, error) {
	var exists int
	err := tx.QueryRow("SELECT 1 FROM services WHERE id = ?", serviceID).Scan(&exists)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err == io.EOF {
		return nil
	} else if err != nil {
		return err
	}
	return fmt.Errorf("multiple JSON values are not allowed")
}
