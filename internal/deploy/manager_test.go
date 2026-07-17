package deploy

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/homeserv/homeserv/internal/container"
	"github.com/homeserv/homeserv/internal/database"
	"github.com/homeserv/homeserv/internal/jobs"
)

func TestLoadEnvironmentVariables(t *testing.T) {
	t.Parallel()
	db := openDeployTestDB(t)
	defer db.Close()
	insertDeployTestService(t, db, "svc-env")

	rows := []struct {
		id    string
		key   string
		value string
	}{
		{id: "env-1", key: "APP_ENV", value: "production"},
		{id: "env-2", key: "DATABASE_URL", value: "postgres://db/app"},
		{id: "env-3", key: "EMPTY_VALUE", value: ""},
	}
	for _, row := range rows {
		if _, err := db.Exec(
			"INSERT INTO environment_variables (id, service_id, key, value) VALUES (?, ?, ?, ?)",
			row.id, "svc-env", row.key, row.value,
		); err != nil {
			t.Fatal(err)
		}
	}

	manager := &Manager{db: db}
	got, err := manager.loadEnvironmentVariables("svc-env")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"APP_ENV":      "production",
		"DATABASE_URL": "postgres://db/app",
		"EMPTY_VALUE":  "",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("environment variables = %#v, want %#v", got, want)
	}
}

func TestLoadEnvironmentVariablesReturnsEmptyMap(t *testing.T) {
	t.Parallel()
	db := openDeployTestDB(t)
	defer db.Close()
	insertDeployTestService(t, db, "svc-empty")

	manager := &Manager{db: db}
	got, err := manager.loadEnvironmentVariables("svc-empty")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("environment variables = %#v, want non-nil empty map", got)
	}
}

func TestLoadEnvironmentVariablesReturnsDatabaseError(t *testing.T) {
	t.Parallel()
	db := openDeployTestDB(t)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	manager := &Manager{db: db}
	if _, err := manager.loadEnvironmentVariables("svc"); err == nil {
		t.Fatal("expected database query error")
	}
}

func TestJobProgressIsStoredByJob(t *testing.T) {
	t.Parallel()
	db := openDeployTestDB(t)
	defer db.Close()
	insertDeployTestService(t, db, "svc-progress")

	jobManager := jobs.NewManager(db)
	job, err := jobManager.Create(context.Background(), jobs.CreateInput{
		ID:       "job-progress",
		Type:     "deploy",
		TargetID: "svc-progress",
		LockKey:  "deploy:svc-progress",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := jobManager.Start(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}

	manager := &Manager{db: db, progress: make(map[string][]ProgressEntry)}
	manager.addJobProgress(jobManager, "svc-progress", job.ID, "build", 42, "building image", "info")

	updated, err := jobManager.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Stage != "build" || updated.Progress != 42 || updated.Message != "building image" {
		t.Fatalf("job progress = %+v", updated)
	}
	entries := manager.GetJobProgress("svc-progress", job.ID)
	if len(entries) != 1 || entries[0].Step != "build" || entries[0].Message != "building image" {
		t.Fatalf("deployment progress = %+v", entries)
	}
	var storedJobID string
	if err := db.QueryRow("SELECT job_id FROM deploy_logs WHERE service_id = ?", "svc-progress").Scan(&storedJobID); err != nil {
		t.Fatal(err)
	}
	if storedJobID != job.ID {
		t.Fatalf("stored job id = %q, want %q", storedJobID, job.ID)
	}
}

func TestRecoverServicesCleansInterruptedCandidateRevisions(t *testing.T) {
	t.Parallel()
	db := openDeployTestDB(t)
	defer db.Close()

	tests := []struct {
		serviceID string
		revision  string
		jobID     string
		state     string
		removeErr error
		wantState string
	}{
		{
			serviceID: "svc-building",
			revision:  "rev-building",
			jobID:     "job-building-123456",
			state:     RevisionBuilding,
			wantState: RevisionFailed,
		},
		{
			serviceID: "svc-missing",
			revision:  "rev-missing",
			jobID:     "job-missing-123456",
			state:     RevisionCandidate,
			removeErr: errors.New("no such container"),
			wantState: RevisionFailed,
		},
		{
			serviceID: "svc-retry",
			revision:  "rev-retry",
			jobID:     "job-retry-123456",
			state:     RevisionCandidate,
			removeErr: errors.New("container runtime unavailable"),
			wantState: RevisionCandidate,
		},
	}

	runtime := newRecoveryContainerRuntime()
	for _, test := range tests {
		insertDeployTestService(t, db, test.serviceID)
		if _, err := db.Exec(`INSERT INTO deployment_revisions
			(id, service_id, job_id, image_tag, config_json, state)
			VALUES (?, ?, ?, ?, '{}', ?)`,
			test.revision, test.serviceID, test.jobID, "image:"+test.revision, test.state,
		); err != nil {
			t.Fatal(err)
		}
		candidateName := "svc_" + test.serviceID + "_candidate_" + shortID(test.jobID)
		if test.removeErr != nil {
			runtime.removeErrors[candidateName] = test.removeErr
		}
	}

	manager := &Manager{db: db, container: runtime, progress: make(map[string][]ProgressEntry)}
	manager.RecoverServices()

	for _, test := range tests {
		candidateName := "svc_" + test.serviceID + "_candidate_" + shortID(test.jobID)
		if !containsString(runtime.removeCalls, candidateName) {
			t.Errorf("candidate %q was not removed; calls = %v", candidateName, runtime.removeCalls)
		}
		var state string
		if err := db.QueryRow("SELECT state FROM deployment_revisions WHERE id = ?", test.revision).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state != test.wantState {
			t.Errorf("revision %s state = %q, want %q", test.revision, state, test.wantState)
		}
	}
}

func TestRecoverServicesReconcilesInterruptedSwitchFromActiveRevision(t *testing.T) {
	t.Parallel()
	db := openDeployTestDB(t)
	defer db.Close()
	insertDeployTestService(t, db, "svc-switch")

	if _, err := db.Exec(`UPDATE services SET status='deploying', container_id='old-container',
		project_type='python', runtime_version='3.9', port=9999, memory_limit_mb=128,
		disk_limit_gb=1, cpu_limit=0.5 WHERE id='svc-switch'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO environment_variables (id, service_id, key, value)
		VALUES ('old-env', 'svc-switch', 'APP_ENV', 'stale')`); err != nil {
		t.Fatal(err)
	}

	config := revisionConfig{
		ProjectType:    "nodejs",
		RuntimeVersion: "22",
		MemoryMB:       768,
		DiskGB:         8,
		CPULimit:       1.5,
		Port:           4100,
		ProjectSource:  "git",
		ProjectPath:    "/var/lib/homeserv/projects/svc-switch",
		GitURL:         "https://example.com/repo.git",
		GitBranch:      "release",
		EnvVars: []revisionEnv{
			{Key: "APP_ENV", Value: "production"},
			{Key: "TOKEN", Value: "secret", IsSecret: true},
		},
		Network: "homeserv_internal",
	}
	configJSON, err := config.marshal()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO deployment_revisions
		(id, service_id, job_id, image_tag, config_json, state, health_message, activated_at)
		VALUES ('rev-active', 'svc-switch', 'job-active-123456', 'homeserv_svc-switch:rev-active',
			?, 'active', 'healthy', datetime('now'))`, configJSON); err != nil {
		t.Fatal(err)
	}

	runtime := newRecoveryContainerRuntime()
	runtime.images["homeserv_svc-switch:rev-active"] = true
	clearedBeforeCreate := false
	runtime.createFunc = func(_ container.CreateOpts) (string, error) {
		var containerID string
		if err := db.QueryRow("SELECT container_id FROM services WHERE id='svc-switch'").Scan(&containerID); err != nil {
			return "", err
		}
		clearedBeforeCreate = containerID == ""
		return "recovered-container", nil
	}
	manager := &Manager{db: db, container: runtime, progress: make(map[string][]ProgressEntry)}
	manager.RecoverServices()

	if !clearedBeforeCreate {
		t.Fatal("old database container reference was not cleared before recreation")
	}
	if !containsString(runtime.removeCalls, "svc_svc-switch") {
		t.Fatalf("canonical container was not removed; calls = %v", runtime.removeCalls)
	}
	if !containsString(runtime.removeCalls, "old-container") {
		t.Fatalf("referenced old container was not removed; calls = %v", runtime.removeCalls)
	}
	if len(runtime.createCalls) != 1 {
		t.Fatalf("create calls = %d, want 1", len(runtime.createCalls))
	}
	create := runtime.createCalls[0]
	if create.Name != "svc_svc-switch" || create.Image != "homeserv_svc-switch:rev-active" ||
		create.Port != 4100 || create.MemoryMB != 768 || create.DiskGB != 8 || create.CPULimit != 1.5 ||
		create.PublishRandomPort {
		t.Fatalf("recovered create options = %+v", create)
	}
	if create.EnvVars["APP_ENV"] != "production" || create.EnvVars["TOKEN"] != "secret" {
		t.Fatalf("recovered environment = %#v", create.EnvVars)
	}
	if create.Labels["homeserv.revision_id"] != "rev-active" ||
		create.Labels["homeserv.job_id"] != "job-active-123456" {
		t.Fatalf("recovered labels = %#v", create.Labels)
	}

	var status, containerID, imageID, projectType, runtimeVersion, gitBranch string
	var port, memoryMB, diskGB int
	var cpuLimit float64
	if err := db.QueryRow(`SELECT status, container_id, image_id, project_type, runtime_version,
		port, memory_limit_mb, disk_limit_gb, cpu_limit, git_branch
		FROM services WHERE id='svc-switch'`).Scan(
		&status, &containerID, &imageID, &projectType, &runtimeVersion,
		&port, &memoryMB, &diskGB, &cpuLimit, &gitBranch,
	); err != nil {
		t.Fatal(err)
	}
	if status != "running" || containerID != "recovered-container" ||
		imageID != "homeserv_svc-switch:rev-active" || projectType != "nodejs" ||
		runtimeVersion != "22" || port != 4100 || memoryMB != 768 || diskGB != 8 ||
		cpuLimit != 1.5 || gitBranch != "release" {
		t.Fatalf("recovered service = status %q, container %q, image %q, type %q, runtime %q, port %d, memory %d, disk %d, cpu %v, branch %q",
			status, containerID, imageID, projectType, runtimeVersion, port, memoryMB, diskGB, cpuLimit, gitBranch)
	}

	gotEnv, err := manager.loadRevisionEnvironment("svc-switch")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotEnv, config.EnvVars) {
		t.Fatalf("restored environment = %#v, want %#v", gotEnv, config.EnvVars)
	}
}

func TestRecoverServicesRemovesRecreatedContainerWhenDatabaseSaveFails(t *testing.T) {
	t.Parallel()
	db := openDeployTestDB(t)
	defer db.Close()
	insertDeployTestService(t, db, "svc-save-failure")
	if _, err := db.Exec(`UPDATE services SET status='running', container_id='old-container'
		WHERE id='svc-save-failure'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER reject_recovered_container
		BEFORE UPDATE OF container_id ON services
		WHEN NEW.container_id = 'recreated-container'
		BEGIN SELECT RAISE(FAIL, 'injected save failure'); END`); err != nil {
		t.Fatal(err)
	}

	runtime := newRecoveryContainerRuntime()
	runtime.images["homeserv_svc-save-failure:latest"] = true
	runtime.running["old-container"] = false
	runtime.startErrors["old-container"] = errors.New("old container unavailable")
	runtime.createFunc = func(_ container.CreateOpts) (string, error) {
		return "recreated-container", nil
	}
	manager := &Manager{db: db, container: runtime, progress: make(map[string][]ProgressEntry)}
	manager.RecoverServices()

	if !containsString(runtime.removeCalls, "recreated-container") {
		t.Fatalf("unpersisted container was not removed; calls = %v", runtime.removeCalls)
	}
	var status string
	if err := db.QueryRow("SELECT status FROM services WHERE id='svc-save-failure'").Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "error" {
		t.Fatalf("service status = %q, want error", status)
	}
}

type recoveryContainerRuntime struct {
	*fakeContainerRuntime
	running      map[string]bool
	startErrors  map[string]error
	removeErrors map[string]error
}

func newRecoveryContainerRuntime() *recoveryContainerRuntime {
	return &recoveryContainerRuntime{
		fakeContainerRuntime: newFakeContainerRuntime(),
		running:              make(map[string]bool),
		startErrors:          make(map[string]error),
		removeErrors:         make(map[string]error),
	}
}

func (f *recoveryContainerRuntime) Start(containerID string) error {
	return f.startErrors[containerID]
}

func (f *recoveryContainerRuntime) Remove(containerID string) error {
	return f.RemoveContext(context.Background(), containerID)
}

func (f *recoveryContainerRuntime) RemoveContext(ctx context.Context, containerID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.removeCalls = append(f.removeCalls, containerID)
	return f.removeErrors[containerID]
}

func (f *recoveryContainerRuntime) IsRunning(containerID string) bool {
	running, ok := f.running[containerID]
	if !ok {
		return true
	}
	return running
}

func (f *recoveryContainerRuntime) IsRunningContext(ctx context.Context, containerID string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return f.IsRunning(containerID), nil
}

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

var _ containerRuntime = (*recoveryContainerRuntime)(nil)

func openDeployTestDB(t *testing.T) *database.DB {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "homeserv.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(); err != nil {
		db.Close()
		t.Fatal(err)
	}
	return db
}

func insertDeployTestService(t *testing.T, db *database.DB, id string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO services
		(id, name, project_type, runtime_version, status, port, memory_limit_mb, disk_limit_gb, cpu_limit, project_source, project_path)
		VALUES (?, ?, 'nodejs', '20', 'stopped', 3000, 512, 5, 1.0, 'upload', 'C:\\project')`, id, id)
	if err != nil {
		t.Fatal(err)
	}
}
