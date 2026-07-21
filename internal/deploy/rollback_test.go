package deploy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/homeserv/homeserv/internal/container"
	"github.com/homeserv/homeserv/internal/healthcheck"
)

func TestRollbackJobActivatesTargetAndRestoresSnapshot(t *testing.T) {
	t.Parallel()
	db := openDeployTestDB(t)
	defer db.Close()
	insertDeployTestService(t, db, "svc-rollback")
	if _, err := db.Exec(`UPDATE services SET status='running', container_id='current-container',
		image_id='image-current' WHERE id='svc-rollback'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO environment_variables (id, service_id, key, value, is_secret)
		VALUES ('current-env', 'svc-rollback', 'VERSION', 'current', 0)`); err != nil {
		t.Fatal(err)
	}

	currentConfig := testRevisionConfig(3000, []revisionEnv{{Key: "VERSION", Value: "current"}})
	targetConfig := testRevisionConfig(8080, []revisionEnv{
		{Key: "VERSION", Value: "target"},
		{Key: "API_TOKEN", Value: "secret", IsSecret: true},
	})
	targetConfig.ProjectType = "python"
	targetConfig.RuntimeVersion = "3.13"
	targetConfig.HealthCheck = healthcheck.Config{
		Type:             healthcheck.TypeHTTP,
		Path:             "/ready",
		ExpectedStatus:   204,
		TimeoutSeconds:   5,
		IntervalSeconds:  15,
		FailureThreshold: 2,
	}
	current := Revision{
		ID:         "rev-current",
		ServiceID:  "svc-rollback",
		JobID:      "deploy-current",
		ImageTag:   "image-current",
		ConfigJSON: mustRevisionConfigJSON(t, currentConfig),
		State:      RevisionActive,
	}
	target := Revision{
		ID:         "rev-target",
		ServiceID:  "svc-rollback",
		JobID:      "deploy-target",
		ImageTag:   "image-target",
		ConfigJSON: mustRevisionConfigJSON(t, targetConfig),
		State:      RevisionSuperseded,
	}
	insertDeployTestRevision(t, db, current, "2026-07-14 10:00:00")
	insertDeployTestRevision(t, db, target, "2026-07-14 09:00:00")

	runtime := newFakeContainerRuntime()
	runtime.images[current.ImageTag] = true
	runtime.images[target.ImageTag] = true
	runtime.createFunc = func(opts container.CreateOpts) (string, error) {
		if opts.PublishRandomPort {
			return "candidate-container", nil
		}
		if opts.Image == target.ImageTag {
			return "target-container", nil
		}
		return "", fmt.Errorf("unexpected image %s", opts.Image)
	}
	manager := &Manager{
		db:        db,
		container: runtime,
		wsl:       &fakeWSLRuntime{probeOutput: "204"},
		progress:  make(map[string][]ProgressEntry),
	}
	if err := manager.RollbackJob(context.Background(), nil, "rollback-job", target.ServiceID, target.ID); err != nil {
		t.Fatal(err)
	}

	assertRevisionState(t, db, current.ID, RevisionSuperseded)
	assertRevisionState(t, db, target.ID, RevisionActive)
	var status, containerID, imageID, projectType, runtimeVersion, healthType, healthPath string
	var port, expectedStatus, timeoutSeconds, intervalSeconds, failureThreshold int
	if err := db.QueryRow(`SELECT status, container_id, image_id, project_type,
		runtime_version, port, health_check_type, health_check_path,
		health_check_expected_status, health_check_timeout_seconds,
		health_check_interval_seconds, health_check_failure_threshold
		FROM services WHERE id = ?`, target.ServiceID).Scan(
		&status, &containerID, &imageID, &projectType, &runtimeVersion, &port,
		&healthType, &healthPath, &expectedStatus, &timeoutSeconds, &intervalSeconds,
		&failureThreshold,
	); err != nil {
		t.Fatal(err)
	}
	if status != "running" || containerID != "target-container" || imageID != target.ImageTag ||
		projectType != "python" || runtimeVersion != "3.13" || port != 8080 {
		t.Fatalf("rolled back service state is incorrect")
	}
	if healthType != "http" || healthPath != "/ready" || expectedStatus != 204 ||
		timeoutSeconds != 5 || intervalSeconds != 15 || failureThreshold != 2 {
		t.Fatalf("rolled back health check is incorrect")
	}
	environment, err := manager.loadRevisionEnvironment(target.ServiceID)
	if err != nil {
		t.Fatal(err)
	}
	if len(environment) != 2 || environment[0].Key != "API_TOKEN" || !environment[0].IsSecret ||
		environment[1].Key != "VERSION" || environment[1].Value != "target" {
		t.Fatalf("rolled back environment = %+v", environment)
	}
	if len(runtime.createCalls) != 2 {
		t.Fatalf("container create calls = %d, want 2", len(runtime.createCalls))
	}
	if !runtime.createCalls[0].PublishRandomPort || runtime.createCalls[1].PublishRandomPort {
		t.Fatalf("candidate/fixed port modes = %v/%v", runtime.createCalls[0].PublishRandomPort, runtime.createCalls[1].PublishRandomPort)
	}
	if runtime.createCalls[1].Labels["homeserv.job_id"] != "rollback-job" {
		t.Fatalf("fixed container job label = %q", runtime.createCalls[1].Labels["homeserv.job_id"])
	}
}

func TestRollbackJobRestoresActiveRevisionWhenSwitchFails(t *testing.T) {
	t.Parallel()
	db := openDeployTestDB(t)
	defer db.Close()
	insertDeployTestService(t, db, "svc-restore")
	if _, err := db.Exec(`UPDATE services SET status='running', container_id='current-container',
		image_id='image-current' WHERE id='svc-restore'`); err != nil {
		t.Fatal(err)
	}

	current := Revision{
		ID:         "rev-current",
		ServiceID:  "svc-restore",
		JobID:      "deploy-current",
		ImageTag:   "image-current",
		ConfigJSON: mustRevisionConfigJSON(t, testRevisionConfig(3000, nil)),
		State:      RevisionActive,
	}
	target := Revision{
		ID:         "rev-target",
		ServiceID:  "svc-restore",
		JobID:      "deploy-target",
		ImageTag:   "image-target",
		ConfigJSON: mustRevisionConfigJSON(t, testRevisionConfig(8080, nil)),
		State:      RevisionSuperseded,
	}
	insertDeployTestRevision(t, db, current, "2026-07-14 10:00:00")
	insertDeployTestRevision(t, db, target, "2026-07-14 09:00:00")

	runtime := newFakeContainerRuntime()
	runtime.images[current.ImageTag] = true
	runtime.images[target.ImageTag] = true
	runtime.createFunc = func(opts container.CreateOpts) (string, error) {
		switch {
		case opts.PublishRandomPort:
			return "candidate-container", nil
		case opts.Image == target.ImageTag:
			return "", errors.New("target container failed to start")
		case opts.Image == current.ImageTag:
			return "restored-container", nil
		default:
			return "", fmt.Errorf("unexpected image %s", opts.Image)
		}
	}
	manager := &Manager{
		db:        db,
		container: runtime,
		wsl:       &fakeWSLRuntime{},
		progress:  make(map[string][]ProgressEntry),
	}
	err := manager.RollbackJob(context.Background(), nil, "rollback-failed", target.ServiceID, target.ID)
	if err == nil || !strings.Contains(err.Error(), "target container failed to start") {
		t.Fatalf("rollback error = %v", err)
	}

	assertRevisionState(t, db, current.ID, RevisionActive)
	assertRevisionState(t, db, target.ID, RevisionSuperseded)
	var status, containerID, imageID string
	if err := db.QueryRow("SELECT status, container_id, image_id FROM services WHERE id = ?", target.ServiceID).Scan(
		&status, &containerID, &imageID,
	); err != nil {
		t.Fatal(err)
	}
	if status != "running" || containerID != "restored-container" || imageID != current.ImageTag {
		t.Fatalf("restored service = status %q, container %q, image %q", status, containerID, imageID)
	}
	if len(runtime.createCalls) != 3 || runtime.createCalls[2].Image != current.ImageTag {
		t.Fatalf("container create calls = %+v", runtime.createCalls)
	}
}

func TestRollbackJobRechecksTargetStateBeforeSwitch(t *testing.T) {
	t.Parallel()
	db := openDeployTestDB(t)
	defer db.Close()
	insertDeployTestService(t, db, "svc-recheck")
	if _, err := db.Exec(`UPDATE services SET status='running', container_id='current-container',
		image_id='image-current' WHERE id='svc-recheck'`); err != nil {
		t.Fatal(err)
	}
	current := Revision{
		ID:         "rev-current",
		ServiceID:  "svc-recheck",
		JobID:      "deploy-current",
		ImageTag:   "image-current",
		ConfigJSON: mustRevisionConfigJSON(t, testRevisionConfig(3000, nil)),
		State:      RevisionActive,
	}
	target := Revision{
		ID:         "rev-target",
		ServiceID:  "svc-recheck",
		JobID:      "deploy-target",
		ImageTag:   "image-target",
		ConfigJSON: mustRevisionConfigJSON(t, testRevisionConfig(8080, nil)),
		State:      RevisionSuperseded,
	}
	insertDeployTestRevision(t, db, current, "2026-07-14 10:00:00")
	insertDeployTestRevision(t, db, target, "2026-07-14 09:00:00")

	runtime := newFakeContainerRuntime()
	runtime.images[target.ImageTag] = true
	runtime.createFunc = func(opts container.CreateOpts) (string, error) {
		if !opts.PublishRandomPort {
			t.Fatal("fixed-port switch must not start after target state changes")
		}
		return "candidate-container", nil
	}
	wslRuntime := &fakeWSLRuntime{probeFunc: func() error {
		_, err := db.Exec("UPDATE deployment_revisions SET state = ? WHERE id = ?", RevisionFailed, target.ID)
		return err
	}}
	manager := &Manager{
		db:        db,
		container: runtime,
		wsl:       wslRuntime,
		progress:  make(map[string][]ProgressEntry),
	}
	err := manager.RollbackJob(context.Background(), nil, "rollback-race", target.ServiceID, target.ID)
	if !errors.Is(err, ErrRevisionNotRollbackable) {
		t.Fatalf("rollback error = %v, want ErrRevisionNotRollbackable", err)
	}
	if len(runtime.createCalls) != 1 || !runtime.createCalls[0].PublishRandomPort {
		t.Fatalf("container create calls = %+v", runtime.createCalls)
	}
}

func TestRollbackJobCancellationAfterCandidatePreventsSwitch(t *testing.T) {
	t.Parallel()
	db := openDeployTestDB(t)
	defer db.Close()
	insertDeployTestService(t, db, "svc-cancel")
	if _, err := db.Exec(`UPDATE services SET status='running', container_id='current-container',
		image_id='image-current' WHERE id='svc-cancel'`); err != nil {
		t.Fatal(err)
	}
	current := Revision{
		ID:         "rev-current",
		ServiceID:  "svc-cancel",
		JobID:      "deploy-current",
		ImageTag:   "image-current",
		ConfigJSON: mustRevisionConfigJSON(t, testRevisionConfig(3000, nil)),
		State:      RevisionActive,
	}
	target := Revision{
		ID:         "rev-target",
		ServiceID:  "svc-cancel",
		JobID:      "deploy-target",
		ImageTag:   "image-target",
		ConfigJSON: mustRevisionConfigJSON(t, testRevisionConfig(8080, nil)),
		State:      RevisionSuperseded,
	}
	insertDeployTestRevision(t, db, current, "2026-07-14 10:00:00")
	insertDeployTestRevision(t, db, target, "2026-07-14 09:00:00")

	ctx, cancel := context.WithCancel(context.Background())
	runtime := newFakeContainerRuntime()
	runtime.images[target.ImageTag] = true
	runtime.createFunc = func(opts container.CreateOpts) (string, error) {
		if !opts.PublishRandomPort {
			t.Fatal("fixed-port switch must not start after cancellation")
		}
		return "candidate-container", nil
	}
	manager := &Manager{
		db:        db,
		container: runtime,
		wsl: &fakeWSLRuntime{probeFunc: func() error {
			cancel()
			return nil
		}},
		progress: make(map[string][]ProgressEntry),
	}
	err := manager.RollbackJob(ctx, nil, "rollback-cancel", target.ServiceID, target.ID)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("rollback error = %v, want context.Canceled", err)
	}
	if len(runtime.createCalls) != 1 || !runtime.createCalls[0].PublishRandomPort {
		t.Fatalf("container create calls = %+v", runtime.createCalls)
	}
}

func TestValidateRollbackTarget(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		state string
		want  error
	}{
		{name: "superseded", state: RevisionSuperseded},
		{name: "active", state: RevisionActive, want: ErrRevisionAlreadyActive},
		{name: "candidate", state: RevisionCandidate, want: ErrRevisionNotRollbackable},
		{name: "building", state: RevisionBuilding, want: ErrRevisionNotRollbackable},
		{name: "failed", state: RevisionFailed, want: ErrRevisionNotRollbackable},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validateRollbackTarget(&Revision{State: test.state})
			if test.want == nil && err != nil {
				t.Fatalf("validate rollback target: %v", err)
			}
			if test.want != nil && !errors.Is(err, test.want) {
				t.Fatalf("validate rollback target error = %v, want %v", err, test.want)
			}
		})
	}
}

type fakeContainerRuntime struct {
	images             map[string]bool
	imageIDs           map[string]string
	containerImages    map[string]string
	containerImageErrs map[string]error
	imageInspectErrors map[string]error
	tagImageErrors     map[string]error
	removeImageErrors  map[string]error
	inspectImageCalls  map[string]int
	tagImageCalls      [][2]string
	removeImageCalls   []string
	createCalls        []container.CreateOpts
	removeCalls        []string
	createFunc         func(container.CreateOpts) (string, error)
	publishedPort      int
}

func newFakeContainerRuntime() *fakeContainerRuntime {
	return &fakeContainerRuntime{
		images:             make(map[string]bool),
		imageIDs:           make(map[string]string),
		containerImages:    make(map[string]string),
		containerImageErrs: make(map[string]error),
		imageInspectErrors: make(map[string]error),
		tagImageErrors:     make(map[string]error),
		removeImageErrors:  make(map[string]error),
		inspectImageCalls:  make(map[string]int),
		publishedPort:      49152,
	}
}

func (f *fakeContainerRuntime) BuildContext(context.Context, string, string, string) (string, error) {
	return "image", nil
}

func (f *fakeContainerRuntime) Create(opts container.CreateOpts) (string, error) {
	return f.CreateContext(context.Background(), opts)
}

func (f *fakeContainerRuntime) CreateContext(ctx context.Context, opts container.CreateOpts) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	f.createCalls = append(f.createCalls, opts)
	if f.createFunc != nil {
		return f.createFunc(opts)
	}
	return fmt.Sprintf("container-%d", len(f.createCalls)), nil
}

func (f *fakeContainerRuntime) Start(string) error { return nil }

func (f *fakeContainerRuntime) Remove(containerID string) error {
	return f.RemoveContext(context.Background(), containerID)
}

func (f *fakeContainerRuntime) RemoveContext(ctx context.Context, containerID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.removeCalls = append(f.removeCalls, containerID)
	return nil
}

func (f *fakeContainerRuntime) IsRunning(string) bool { return true }

func (f *fakeContainerRuntime) IsRunningContext(ctx context.Context, _ string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return true, nil
}

func (f *fakeContainerRuntime) GetPublishedPortContext(ctx context.Context, _ string, _ int) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return f.publishedPort, nil
}

func (f *fakeContainerRuntime) GetImageContext(ctx context.Context, containerID string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := f.containerImageErrs[containerID]; err != nil {
		return "", err
	}
	if image := f.containerImages[containerID]; image != "" {
		return image, nil
	}
	return "", errors.New("container image unavailable")
}

func (f *fakeContainerRuntime) ImageExistsContext(ctx context.Context, image string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	f.inspectImageCalls[image]++
	if err := f.imageInspectErrors[image]; err != nil {
		return false, err
	}
	return f.images[image], nil
}

func (f *fakeContainerRuntime) RemoveImageContext(ctx context.Context, image string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.removeImageCalls = append(f.removeImageCalls, image)
	if err := f.removeImageErrors[image]; err != nil {
		return err
	}
	f.images[image] = false
	return nil
}

func (f *fakeContainerRuntime) TagImageContext(ctx context.Context, source, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.tagImageCalls = append(f.tagImageCalls, [2]string{source, target})
	if err := f.tagImageErrors[target]; err != nil {
		return err
	}
	if !f.images[source] {
		return fmt.Errorf("source image %s is unavailable", source)
	}
	f.images[target] = true
	f.imageIDs[target] = f.imageIDs[source]
	return nil
}

type fakeWSLRuntime struct {
	probeFunc   func() error
	probeOutput string
}

func (f *fakeWSLRuntime) RunContextWithTimeout(ctx context.Context, _ time.Duration, _ string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if f.probeFunc != nil {
		return "", f.probeFunc()
	}
	return "", nil
}

func (f *fakeWSLRuntime) RunArgsContext(ctx context.Context, _ string, _ ...string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return "", nil
}

func (f *fakeWSLRuntime) RunArgsContextWithTimeout(ctx context.Context, _ time.Duration, executable string, _ ...string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if f.probeFunc != nil {
		return "", f.probeFunc()
	}
	if executable == "curl" {
		if f.probeOutput != "" {
			return f.probeOutput, nil
		}
		return "200", nil
	}
	return "", nil
}

func (f *fakeWSLRuntime) WindowsPathContext(_ context.Context, path string) (string, error) {
	return path, nil
}

func (f *fakeWSLRuntime) WriteFileContext(context.Context, string, []byte, uint32) error {
	return nil
}

var _ containerRuntime = (*fakeContainerRuntime)(nil)
var _ wslRuntime = (*fakeWSLRuntime)(nil)
