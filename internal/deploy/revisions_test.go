package deploy

import (
	"errors"
	"reflect"
	"sort"
	"testing"

	"github.com/homeserv/homeserv/internal/database"
)

func TestActivateRevisionRestoresConfigurationAndEnvironment(t *testing.T) {
	t.Parallel()
	db := openDeployTestDB(t)
	defer db.Close()
	insertDeployTestService(t, db, "svc-activate")
	if _, err := db.Exec(`INSERT INTO environment_variables (id, service_id, key, value, is_secret)
		VALUES ('old-env', 'svc-activate', 'OLD_KEY', 'old', 0)`); err != nil {
		t.Fatal(err)
	}

	currentConfig := testRevisionConfig(3000, []revisionEnv{{Key: "OLD_KEY", Value: "old"}})
	targetConfig := revisionConfig{
		ProjectType:    "python",
		RuntimeVersion: "3.13",
		MemoryMB:       1024,
		DiskGB:         12,
		CPULimit:       2.5,
		Port:           8080,
		ProjectSource:  "git",
		ProjectPath:    "/srv/app",
		GitURL:         "https://example.com/app.git",
		GitBranch:      "release",
		EnvVars: []revisionEnv{
			{Key: "APP_ENV", Value: "production"},
			{Key: "TOKEN", Value: "secret", IsSecret: true},
		},
		Network: "homeserv_internal",
	}
	current := Revision{
		ID:         "rev-current",
		ServiceID:  "svc-activate",
		JobID:      "job-current",
		ImageTag:   "homeserv_svc-activate:rev-current",
		ConfigJSON: mustRevisionConfigJSON(t, currentConfig),
		State:      RevisionActive,
	}
	target := Revision{
		ID:            "rev-target",
		ServiceID:     "svc-activate",
		JobID:         "job-target",
		ImageTag:      "homeserv_svc-activate:rev-target",
		ConfigJSON:    mustRevisionConfigJSON(t, targetConfig),
		State:         RevisionSuperseded,
		HealthMessage: "candidate passed",
	}
	insertDeployTestRevision(t, db, current, "2026-07-14 10:00:00")
	insertDeployTestRevision(t, db, target, "2026-07-14 09:00:00")

	manager := &Manager{db: db}
	if err := manager.activateRevision(target, "container-target", &targetConfig); err != nil {
		t.Fatal(err)
	}

	assertRevisionState(t, db, current.ID, RevisionSuperseded)
	assertRevisionState(t, db, target.ID, RevisionActive)
	var (
		projectType, runtimeVersion, status, containerID, imageID string
		port, memoryMB, diskGB                                    int
		cpuLimit                                                  float64
	)
	if err := db.QueryRow(`SELECT project_type, runtime_version, status, container_id, image_id,
		port, memory_limit_mb, disk_limit_gb, cpu_limit FROM services WHERE id = ?`, target.ServiceID).Scan(
		&projectType, &runtimeVersion, &status, &containerID, &imageID,
		&port, &memoryMB, &diskGB, &cpuLimit,
	); err != nil {
		t.Fatal(err)
	}
	if projectType != "python" || runtimeVersion != "3.13" || status != "running" ||
		containerID != "container-target" || imageID != target.ImageTag ||
		port != 8080 || memoryMB != 1024 || diskGB != 12 || cpuLimit != 2.5 {
		t.Fatalf("restored service configuration is incorrect")
	}

	type envValue struct {
		Value    string
		IsSecret int
	}
	gotEnv := make(map[string]envValue)
	rows, err := db.Query(`SELECT key, value, is_secret FROM environment_variables
		WHERE service_id = ? ORDER BY key`, target.ServiceID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var value envValue
		if err := rows.Scan(&key, &value.Value, &value.IsSecret); err != nil {
			t.Fatal(err)
		}
		gotEnv[key] = value
	}
	wantEnv := map[string]envValue{
		"APP_ENV": {Value: "production", IsSecret: 0},
		"TOKEN":   {Value: "secret", IsSecret: 1},
	}
	if !reflect.DeepEqual(gotEnv, wantEnv) {
		t.Fatalf("restored environment = %#v, want %#v", gotEnv, wantEnv)
	}
}

func TestPruneRevisionsOnlyDeletesEligibleRowsAfterImageCleanup(t *testing.T) {
	t.Parallel()
	db := openDeployTestDB(t)
	defer db.Close()
	insertDeployTestService(t, db, "svc-prune")

	revisions := []struct {
		id, state, createdAt string
	}{
		{"r10", RevisionActive, "2026-07-14 10:00:00"},
		{"r09", RevisionSuperseded, "2026-07-14 09:00:00"},
		{"r08", RevisionFailed, "2026-07-14 08:00:00"},
		{"r07", RevisionCandidate, "2026-07-14 07:00:00"},
		{"r06", RevisionBuilding, "2026-07-14 06:00:00"},
		{"r05", RevisionSuperseded, "2026-07-14 05:00:00"},
		{"r04", RevisionFailed, "2026-07-14 04:00:00"},
		{"r03", RevisionCandidate, "2026-07-14 03:00:00"},
		{"r02", RevisionSuperseded, "2026-07-14 02:00:00"},
		{"r01", RevisionFailed, "2026-07-14 01:00:00"},
		{"r00", RevisionBuilding, "2026-07-14 00:00:00"},
	}
	for _, item := range revisions {
		insertDeployTestRevision(t, db, Revision{
			ID:         item.id,
			ServiceID:  "svc-prune",
			JobID:      "job-" + item.id,
			ImageTag:   "image-" + item.id,
			ConfigJSON: mustRevisionConfigJSON(t, testRevisionConfig(3000, nil)),
			State:      item.state,
		}, item.createdAt)
	}

	runtime := newFakeContainerRuntime()
	runtime.images["image-r05"] = true
	runtime.images["image-r04"] = false
	runtime.images["image-r02"] = true
	runtime.images["image-r01"] = true
	runtime.removeImageErrors["image-r02"] = errors.New("image is still in use")
	runtime.imageInspectErrors["image-r01"] = errors.New("image store unavailable")
	manager := &Manager{db: db, container: runtime}
	err := manager.pruneRevisions("svc-prune", 5)
	if err == nil {
		t.Fatal("expected cleanup errors for images that could not be removed or inspected")
	}

	wantRemaining := []string{"r00", "r01", "r02", "r03", "r06", "r07", "r08", "r09", "r10"}
	gotRemaining := revisionIDs(t, db, "svc-prune")
	if !reflect.DeepEqual(gotRemaining, wantRemaining) {
		t.Fatalf("remaining revisions = %v, want %v", gotRemaining, wantRemaining)
	}
	if runtime.images["image-r05"] {
		t.Fatal("successfully pruned image still exists")
	}
	if !reflect.DeepEqual(runtime.removeImageCalls, []string{"image-r05", "image-r02"}) {
		t.Fatalf("removed images = %v", runtime.removeImageCalls)
	}
	for _, protected := range []string{"image-r03", "image-r00"} {
		if runtime.inspectImageCalls[protected] != 0 {
			t.Fatalf("protected revision image %s was inspected for pruning", protected)
		}
	}
}

func TestRecoveryImageTagPrefersActiveRevision(t *testing.T) {
	t.Parallel()
	db := openDeployTestDB(t)
	defer db.Close()
	insertDeployTestService(t, db, "svc-active-image")
	insertDeployTestService(t, db, "svc-legacy-image")
	insertDeployTestRevision(t, db, Revision{
		ID:         "rev-active-image",
		ServiceID:  "svc-active-image",
		JobID:      "job-active-image",
		ImageTag:   "homeserv_svc-active-image:rev-deadbeef",
		ConfigJSON: mustRevisionConfigJSON(t, testRevisionConfig(3000, nil)),
		State:      RevisionActive,
	}, "2026-07-14 10:00:00")

	manager := &Manager{db: db}
	got, err := manager.recoveryImageTag("svc-active-image")
	if err != nil {
		t.Fatal(err)
	}
	if got != "homeserv_svc-active-image:rev-deadbeef" {
		t.Fatalf("active recovery image = %q", got)
	}
	got, err = manager.recoveryImageTag("svc-legacy-image")
	if err != nil {
		t.Fatal(err)
	}
	if got != "homeserv_svc-legacy-image:latest" {
		t.Fatalf("legacy recovery image = %q", got)
	}
}

func testRevisionConfig(port int, env []revisionEnv) revisionConfig {
	return revisionConfig{
		ProjectType:    "nodejs",
		RuntimeVersion: "20",
		MemoryMB:       512,
		DiskGB:         5,
		CPULimit:       1,
		Port:           port,
		ProjectSource:  "upload",
		ProjectPath:    `C:\project`,
		EnvVars:        env,
		Network:        "homeserv_internal",
	}
}

func mustRevisionConfigJSON(t *testing.T, config revisionConfig) string {
	t.Helper()
	raw, err := config.marshal()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func insertDeployTestRevision(t *testing.T, db *database.DB, revision Revision, createdAt string) {
	t.Helper()
	activatedAt := any(nil)
	if revision.State == RevisionActive {
		activatedAt = createdAt
	}
	_, err := db.Exec(`INSERT INTO deployment_revisions
		(id, service_id, job_id, image_tag, source_commit, config_json, state,
		health_message, created_at, activated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		revision.ID, revision.ServiceID, revision.JobID, revision.ImageTag,
		revision.SourceCommit, revision.ConfigJSON, revision.State,
		revision.HealthMessage, createdAt, activatedAt,
	)
	if err != nil {
		t.Fatal(err)
	}
}

func assertRevisionState(t *testing.T, db *database.DB, revisionID, want string) {
	t.Helper()
	var got string
	if err := db.QueryRow("SELECT state FROM deployment_revisions WHERE id = ?", revisionID).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("revision %s state = %q, want %q", revisionID, got, want)
	}
}

func revisionIDs(t *testing.T, db *database.DB, serviceID string) []string {
	t.Helper()
	rows, err := db.Query("SELECT id FROM deployment_revisions WHERE service_id = ?", serviceID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(ids)
	return ids
}
