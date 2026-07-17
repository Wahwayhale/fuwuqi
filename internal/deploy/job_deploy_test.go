package deploy

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/homeserv/homeserv/internal/jobs"
)

func TestIsPortInUseError(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "address already in use", err: errors.New("bind: address already in use"), want: true},
		{name: "allocated by runtime", err: errors.New("port is already allocated"), want: true},
		{name: "short bind message", err: errors.New("Bind: address in use"), want: true},
		{name: "unrelated create failure", err: errors.New("image not found"), want: false},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := isPortInUseError(test.err); got != test.want {
				t.Fatalf("isPortInUseError(%q) = %v, want %v", test.err, got, test.want)
			}
		})
	}
}

func TestRevisionIdentifiersAreStableAndBounded(t *testing.T) {
	t.Parallel()
	const jobID = "ABCDEF1234567890"
	if got, want := revisionID(jobID), "rev-abcdef123456"; got != want {
		t.Fatalf("revisionID() = %q, want %q", got, want)
	}
	if got, want := revisionImageTag("svc-1", jobID), "homeserv_svc-1:rev-abcdef123456"; got != want {
		t.Fatalf("revisionImageTag() = %q, want %q", got, want)
	}
}

func TestEnsureFallbackRevisionRejectsMissingActiveImage(t *testing.T) {
	t.Parallel()
	db := openDeployTestDB(t)
	defer db.Close()
	insertDeployTestService(t, db, "svc-missing-fallback")
	configJSON := mustRevisionConfigJSON(t, testRevisionConfig(3000, nil))
	insertDeployTestRevision(t, db, Revision{
		ID:         "rev-active",
		ServiceID:  "svc-missing-fallback",
		JobID:      "job-active",
		ImageTag:   "image-missing",
		ConfigJSON: configJSON,
		State:      RevisionActive,
	}, "2026-07-14 10:00:00")

	manager := &Manager{db: db, container: newFakeContainerRuntime()}
	_, err := manager.ensureFallbackRevision(
		context.Background(),
		serviceDeploymentState{ContainerID: "current-container"},
		"svc-missing-fallback",
		"job-new",
		configJSON,
	)
	if err == nil || !strings.Contains(err.Error(), "active rollback image") {
		t.Fatalf("ensureFallbackRevision() error = %v, want unavailable active image", err)
	}
}

func TestEnsureFallbackRevisionUsesAvailableLegacyImage(t *testing.T) {
	t.Parallel()
	db := openDeployTestDB(t)
	defer db.Close()
	insertDeployTestService(t, db, "svc-legacy-fallback")
	configJSON := mustRevisionConfigJSON(t, testRevisionConfig(3000, nil))
	runtime := newFakeContainerRuntime()
	runtime.images["image-legacy"] = true
	manager := &Manager{db: db, container: runtime}

	revision, err := manager.ensureFallbackRevision(
		context.Background(),
		serviceDeploymentState{ContainerID: "current-container", ImageID: "image-legacy"},
		"svc-legacy-fallback",
		"job-new",
		configJSON,
	)
	if err != nil {
		t.Fatal(err)
	}
	// The legacy image must be pinned under a revision-scoped tag: services.image_id
	// is a mutable tag that the next build overwrites, which would silently break
	// automatic rollback if the revision referenced it directly.
	wantTag := legacyRevisionImageTag("svc-legacy-fallback", "job-new")
	if revision == nil || revision.ImageTag != wantTag || revision.State != RevisionActive {
		t.Fatalf("legacy revision = %+v", revision)
	}
	if len(runtime.tagImageCalls) != 1 || runtime.tagImageCalls[0] != [2]string{"image-legacy", wantTag} {
		t.Fatalf("tag image calls = %v, want image-legacy pinned as %s", runtime.tagImageCalls, wantTag)
	}
}

func TestEnterCriticalSwitchMakesJobNonCancelable(t *testing.T) {
	t.Parallel()
	db := openDeployTestDB(t)
	defer db.Close()
	jobManager := jobs.NewManager(db)
	job, err := jobManager.Create(context.Background(), jobs.CreateInput{
		ID:       "job-critical",
		Type:     "deploy",
		TargetID: "svc-critical",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := jobManager.Start(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}

	manager := &Manager{db: db, progress: make(map[string][]ProgressEntry)}
	if err := manager.enterCriticalSwitch(
		context.Background(), jobManager, "svc-critical", job.ID, "switching",
	); err != nil {
		t.Fatal(err)
	}
	updated, err := jobManager.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Cancelable || updated.Stage != "switch" || updated.Progress != 85 {
		t.Fatalf("critical job = %+v", updated)
	}
	if _, err := jobManager.Cancel(context.Background(), job.ID); !errors.Is(err, jobs.ErrInvalidTransition) {
		t.Fatalf("cancel critical job error = %v, want ErrInvalidTransition", err)
	}
}

func TestEnterCriticalSwitchLosesToPendingCancellation(t *testing.T) {
	t.Parallel()
	db := openDeployTestDB(t)
	defer db.Close()
	jobManager := jobs.NewManager(db)
	job, err := jobManager.Create(context.Background(), jobs.CreateInput{
		ID:       "job-cancel-first",
		Type:     "rollback",
		TargetID: "svc-cancel-first",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := jobManager.Start(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	if err := jobManager.RequestCancel(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}

	manager := &Manager{db: db, progress: make(map[string][]ProgressEntry)}
	err = manager.enterCriticalSwitch(
		context.Background(), jobManager, "svc-cancel-first", job.ID, "switching",
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("enter critical switch error = %v, want context.Canceled", err)
	}
}
