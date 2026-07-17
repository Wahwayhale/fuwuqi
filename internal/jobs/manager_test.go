package jobs

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/homeserv/homeserv/internal/database"
)

func TestCreateGetAndActiveLock(t *testing.T) {
	t.Parallel()
	manager := testManager(t)
	ctx := context.Background()

	job, err := manager.Create(ctx, CreateInput{
		ID:       "first",
		Type:     "deploy",
		TargetID: "service-1",
		Stage:    "waiting",
		Message:  "queued for deployment",
		LockKey:  "service:service-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if job.State != StateQueued || job.Progress != 0 || job.CancelRequested || !job.Cancelable {
		t.Fatalf("unexpected created job: %+v", job)
	}
	if job.CreatedAt == "" || job.UpdatedAt == "" {
		t.Fatalf("timestamps were not populated: %+v", job)
	}

	got, err := manager.Get(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Type != "deploy" || got.TargetID != "service-1" || got.Stage != "waiting" {
		t.Fatalf("unexpected job: %+v", got)
	}

	_, err = manager.Create(ctx, CreateInput{ID: "duplicate", Type: "deploy", LockKey: job.LockKey})
	if !errors.Is(err, ErrActiveJob) {
		t.Fatalf("duplicate active lock error = %v, want %v", err, ErrActiveJob)
	}

	if err := manager.RequestCancel(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	canceled, err := manager.Get(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if canceled.State != StateCanceled || !canceled.CancelRequested || canceled.FinishedAt == nil {
		t.Fatalf("queued cancellation did not finish the job: %+v", canceled)
	}

	if _, err := manager.Create(ctx, CreateInput{ID: "replacement", Type: "deploy", LockKey: job.LockKey}); err != nil {
		t.Fatalf("lock was not released by terminal state: %v", err)
	}
	if _, err := manager.Create(ctx, CreateInput{ID: "unlocked-1", Type: "backup"}); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Create(ctx, CreateInput{ID: "unlocked-2", Type: "backup"}); err != nil {
		t.Fatalf("empty lock key should not be unique: %v", err)
	}
}

func TestRunningLifecycleAndTransitionGuards(t *testing.T) {
	t.Parallel()
	manager := testManager(t)
	ctx := context.Background()

	job := mustCreate(t, manager, CreateInput{ID: "cancel-me", Type: "deploy"})
	if err := manager.UpdateProgress(ctx, job.ID, "build", 10, "building"); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("progress before start error = %v", err)
	}
	if err := manager.Start(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(ctx, job.ID); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("second start error = %v", err)
	}
	if err := manager.UpdateProgress(ctx, job.ID, "build", 35, "building image"); err != nil {
		t.Fatal(err)
	}
	if err := manager.UpdateProgress(ctx, job.ID, "build", 101, "invalid"); !errors.Is(err, ErrInvalidProgress) {
		t.Fatalf("invalid progress error = %v", err)
	}
	if err := manager.MarkCanceled(ctx, job.ID, "too early"); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("cancel without request error = %v", err)
	}
	if err := manager.RequestCancel(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	running, err := manager.Get(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if running.State != StateRunning || !running.CancelRequested || running.FinishedAt != nil {
		t.Fatalf("running cancellation request was not cooperative: %+v", running)
	}
	if err := manager.UpdateProgress(ctx, job.ID, "build", 40, "should stop"); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("progress after cancellation request error = %v", err)
	}
	if err := manager.MarkCanceled(ctx, job.ID, "canceled by user"); err != nil {
		t.Fatal(err)
	}
	finished, err := manager.Get(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.State != StateCanceled || finished.Message != "canceled by user" || finished.FinishedAt == nil {
		t.Fatalf("unexpected canceled job: %+v", finished)
	}
	if err := manager.Fail(ctx, job.ID, "late failure"); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("terminal state was overwritten: %v", err)
	}

	success := mustCreate(t, manager, CreateInput{ID: "success", Type: "backup"})
	if err := manager.Start(ctx, success.ID); err != nil {
		t.Fatal(err)
	}
	if err := manager.Succeed(ctx, success.ID, "backup complete"); err != nil {
		t.Fatal(err)
	}
	succeeded, err := manager.Get(ctx, success.ID)
	if err != nil {
		t.Fatal(err)
	}
	if succeeded.State != StateSucceeded || succeeded.Progress != 100 || succeeded.Message != "backup complete" {
		t.Fatalf("unexpected succeeded job: %+v", succeeded)
	}

	failedJob := mustCreate(t, manager, CreateInput{ID: "failure", Type: "restore"})
	if err := manager.Start(ctx, failedJob.ID); err != nil {
		t.Fatal(err)
	}
	if err := manager.Fail(ctx, failedJob.ID, "restore failed"); err != nil {
		t.Fatal(err)
	}
	failed, err := manager.Get(ctx, failedJob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if failed.State != StateFailed || failed.Error != "restore failed" || failed.FinishedAt == nil {
		t.Fatalf("unexpected failed job: %+v", failed)
	}
}

func TestListFiltersAndLimit(t *testing.T) {
	t.Parallel()
	manager := testManager(t)
	ctx := context.Background()

	one := mustCreate(t, manager, CreateInput{ID: "01", Type: "deploy", TargetID: "svc-1"})
	two := mustCreate(t, manager, CreateInput{ID: "02", Type: "backup", TargetID: "db-1"})
	three := mustCreate(t, manager, CreateInput{ID: "03", Type: "deploy", TargetID: "svc-2"})
	if err := manager.Start(ctx, two.ID); err != nil {
		t.Fatal(err)
	}
	if err := manager.Succeed(ctx, two.ID, "done"); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(ctx, three.ID); err != nil {
		t.Fatal(err)
	}

	active := true
	jobs, err := manager.List(ctx, ListOptions{Active: &active})
	if err != nil {
		t.Fatal(err)
	}
	assertIDs(t, jobs, one.ID, three.ID)

	active = false
	jobs, err = manager.List(ctx, ListOptions{Active: &active})
	if err != nil {
		t.Fatal(err)
	}
	assertIDs(t, jobs, two.ID)

	jobs, err = manager.List(ctx, ListOptions{Type: "deploy", TargetID: "svc-2"})
	if err != nil {
		t.Fatal(err)
	}
	assertIDs(t, jobs, three.ID)

	jobs, err = manager.List(ctx, ListOptions{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 {
		t.Fatalf("limited list length = %d, want 1", len(jobs))
	}
}

func TestInterruptActiveAndErrorClassification(t *testing.T) {
	t.Parallel()
	manager := testManager(t)
	ctx := context.Background()

	queued := mustCreate(t, manager, CreateInput{ID: "queued", Type: "deploy"})
	running := mustCreate(t, manager, CreateInput{ID: "running", Type: "backup"})
	done := mustCreate(t, manager, CreateInput{ID: "done", Type: "restore"})
	if err := manager.Start(ctx, running.ID); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(ctx, done.ID); err != nil {
		t.Fatal(err)
	}
	if err := manager.Succeed(ctx, done.ID, "done"); err != nil {
		t.Fatal(err)
	}

	count, err := manager.InterruptActive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("interrupted count = %d, want 2", count)
	}
	for _, id := range []string{queued.ID, running.ID} {
		job, err := manager.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if job.State != StateInterrupted || job.FinishedAt == nil {
			t.Fatalf("job %s was not interrupted: %+v", id, job)
		}
	}
	terminal, err := manager.Get(ctx, done.ID)
	if err != nil {
		t.Fatal(err)
	}
	if terminal.State != StateSucceeded {
		t.Fatalf("terminal job was overwritten: %+v", terminal)
	}

	if err := manager.Start(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing transition error = %v", err)
	}
	if _, err := manager.Get(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing get error = %v", err)
	}
}

func TestRunCancellationStopsWork(t *testing.T) {
	t.Parallel()
	manager := testManager(t)
	job := mustCreate(t, manager, CreateInput{ID: "run-cancel", Type: "deploy", LockKey: "deploy:svc"})
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- manager.Run(context.Background(), job.ID, "deployment complete", func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		})
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("job did not start")
	}
	if _, err := manager.Cancel(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("run error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("job did not stop after cancellation")
	}

	finished, err := manager.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.State != StateCanceled || !finished.CancelRequested {
		t.Fatalf("unexpected canceled job: %+v", finished)
	}
}

func TestRunCompletesAfterLateCancellation(t *testing.T) {
	t.Parallel()
	manager := testManager(t)
	job := mustCreate(t, manager, CreateInput{ID: "late-cancel", Type: "deploy"})
	critical := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- manager.Run(context.Background(), job.ID, "deployment complete", func(ctx context.Context) error {
			if err := manager.EnterCritical(ctx, job.ID, "switch", 90, "switching deployment"); err != nil {
				return err
			}
			close(critical)
			<-release
			return nil
		})
	}()

	select {
	case <-critical:
	case <-time.After(2 * time.Second):
		t.Fatal("job did not reach critical section")
	}
	if _, err := manager.Cancel(context.Background(), job.ID); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("late cancellation error = %v, want %v", err, ErrInvalidTransition)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	finished, err := manager.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.State != StateSucceeded || finished.CancelRequested || finished.Cancelable {
		t.Fatalf("critical job should finish without accepting late cancellation: %+v", finished)
	}
}

func TestEnterCriticalAndCancelOrdering(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("cancel wins", func(t *testing.T) {
		manager := testManager(t)
		job := mustCreate(t, manager, CreateInput{ID: "cancel-first", Type: "deploy"})
		if err := manager.Start(ctx, job.ID); err != nil {
			t.Fatal(err)
		}
		if err := manager.RequestCancel(ctx, job.ID); err != nil {
			t.Fatal(err)
		}
		if err := manager.EnterCritical(ctx, job.ID, "switch", 90, "switching"); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("enter critical error = %v, want %v", err, ErrInvalidTransition)
		}
		got, err := manager.Get(ctx, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !got.CancelRequested || !got.Cancelable || got.Stage == "switch" {
			t.Fatalf("cancel-first job = %+v", got)
		}
	})

	t.Run("critical section wins", func(t *testing.T) {
		manager := testManager(t)
		job := mustCreate(t, manager, CreateInput{ID: "critical-first", Type: "deploy"})
		if err := manager.Start(ctx, job.ID); err != nil {
			t.Fatal(err)
		}
		if err := manager.EnterCritical(ctx, job.ID, "switch", 90, "switching"); err != nil {
			t.Fatal(err)
		}
		if err := manager.RequestCancel(ctx, job.ID); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("request cancel error = %v, want %v", err, ErrInvalidTransition)
		}
		got, err := manager.Get(ctx, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.CancelRequested || got.Cancelable || got.Stage != "switch" || got.Progress != 90 || got.Message != "switching" {
			t.Fatalf("critical-first job = %+v", got)
		}
	})
}

func TestEnterCriticalAndCancelAreMutuallyExclusive(t *testing.T) {
	t.Parallel()
	manager := testManager(t)
	ctx := context.Background()
	job := mustCreate(t, manager, CreateInput{ID: "critical-race", Type: "deploy"})
	if err := manager.Start(ctx, job.ID); err != nil {
		t.Fatal(err)
	}

	start := make(chan struct{})
	errs := make(chan error, 2)
	var ready sync.WaitGroup
	ready.Add(2)
	go func() {
		ready.Done()
		<-start
		errs <- manager.RequestCancel(ctx, job.ID)
	}()
	go func() {
		ready.Done()
		<-start
		errs <- manager.EnterCritical(ctx, job.ID, "switch", 90, "switching")
	}()
	ready.Wait()
	close(start)

	successes := 0
	invalidTransitions := 0
	for range 2 {
		err := <-errs
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrInvalidTransition):
			invalidTransitions++
		default:
			t.Fatalf("unexpected race error: %v", err)
		}
	}
	if successes != 1 || invalidTransitions != 1 {
		t.Fatalf("race results: successes=%d invalid transitions=%d", successes, invalidTransitions)
	}

	got, err := manager.Get(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CancelRequested != got.Cancelable {
		t.Fatalf("cancel and critical states must be exclusive: %+v", got)
	}
}

func TestExecuteHonorsCancellationRequestedBeforeWorkerStarts(t *testing.T) {
	t.Parallel()
	manager := testManager(t)
	job := mustCreate(t, manager, CreateInput{ID: "cancel-before-worker", Type: "deploy"})
	if err := manager.Start(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Cancel(context.Background(), job.ID); err != nil {
		t.Fatal(err)
	}
	err := manager.Execute(context.Background(), job.ID, "done", func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("execute error = %v, want context.Canceled", err)
	}
	finished, err := manager.Get(context.Background(), job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.State != StateCanceled {
		t.Fatalf("job state = %s, want canceled", finished.State)
	}
}

func testManager(t *testing.T) *Manager {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	statements := []string{
		`CREATE TABLE jobs (
			id TEXT PRIMARY KEY,
			type TEXT NOT NULL,
			target_id TEXT NOT NULL DEFAULT '',
			state TEXT NOT NULL CHECK (state IN ('queued', 'running', 'succeeded', 'failed', 'canceled', 'interrupted')),
			stage TEXT NOT NULL DEFAULT '',
			progress INTEGER NOT NULL DEFAULT 0,
			message TEXT NOT NULL DEFAULT '',
			error TEXT NOT NULL DEFAULT '',
			lock_key TEXT NOT NULL DEFAULT '',
			cancel_requested INTEGER NOT NULL DEFAULT 0,
			cancelable INTEGER NOT NULL DEFAULT 1,
			created_at DATETIME NOT NULL DEFAULT (datetime('now')),
			started_at DATETIME,
			finished_at DATETIME,
			updated_at DATETIME NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE UNIQUE INDEX jobs_active_lock_key
			ON jobs(lock_key)
			WHERE lock_key <> '' AND state IN ('queued', 'running')`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	return NewManager(db)
}

func mustCreate(t *testing.T, manager *Manager, input CreateInput) *Job {
	t.Helper()
	job, err := manager.Create(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

func assertIDs(t *testing.T, jobs []Job, expected ...string) {
	t.Helper()
	want := make(map[string]bool, len(expected))
	for _, id := range expected {
		want[id] = true
	}
	if len(jobs) != len(want) {
		t.Fatalf("jobs length = %d, want %d: %+v", len(jobs), len(want), jobs)
	}
	for _, job := range jobs {
		if !want[job.ID] {
			t.Fatalf("unexpected job id %q in %+v", job.ID, jobs)
		}
	}
}
