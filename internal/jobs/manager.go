package jobs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/homeserv/homeserv/internal/database"
	"modernc.org/sqlite"
)

type State string

const (
	StateQueued      State = "queued"
	StateRunning     State = "running"
	StateSucceeded   State = "succeeded"
	StateFailed      State = "failed"
	StateCanceled    State = "canceled"
	StateInterrupted State = "interrupted"
)

var (
	ErrActiveJob         = errors.New("an active job already holds this lock")
	ErrNotFound          = errors.New("job not found")
	ErrInvalidTransition = errors.New("invalid job state transition")
	ErrInvalidProgress   = errors.New("job progress must be between 0 and 100")
)

type Job struct {
	ID              string  `json:"id"`
	Type            string  `json:"type"`
	TargetID        string  `json:"target_id"`
	State           State   `json:"state"`
	Stage           string  `json:"stage"`
	Progress        int     `json:"progress"`
	Message         string  `json:"message"`
	Error           string  `json:"error"`
	LockKey         string  `json:"lock_key"`
	CancelRequested bool    `json:"cancel_requested"`
	Cancelable      bool    `json:"cancelable"`
	CreatedAt       string  `json:"created_at"`
	StartedAt       *string `json:"started_at,omitempty"`
	FinishedAt      *string `json:"finished_at,omitempty"`
	UpdatedAt       string  `json:"updated_at"`
}

type CreateInput struct {
	ID       string
	Type     string
	TargetID string
	Stage    string
	Message  string
	LockKey  string
}

type ListOptions struct {
	Limit    int
	Active   *bool
	TargetID string
	Type     string
}

type Manager struct {
	db      *database.DB
	mu      sync.Mutex
	cancels map[string]context.CancelFunc
}

func NewManager(db *database.DB) *Manager {
	return &Manager{db: db, cancels: make(map[string]context.CancelFunc)}
}

func (m *Manager) Create(ctx context.Context, input CreateInput) (*Job, error) {
	input.Type = strings.TrimSpace(input.Type)
	if input.Type == "" {
		return nil, fmt.Errorf("job type is required")
	}
	if input.ID == "" {
		var err error
		input.ID, err = newID()
		if err != nil {
			return nil, err
		}
	}

	_, err := m.db.ExecContext(ctx, `
		INSERT INTO jobs (
			id, type, target_id, state, stage, progress, message, error,
			lock_key, cancel_requested, cancelable
		) VALUES (?, ?, ?, ?, ?, 0, ?, '', ?, 0, 1)`,
		input.ID, input.Type, input.TargetID, StateQueued, input.Stage, input.Message, input.LockKey,
	)
	if err != nil {
		if isUniqueConstraint(err) && input.LockKey != "" {
			active, activeErr := m.HasActiveLock(ctx, input.LockKey)
			if activeErr == nil && active {
				return nil, ErrActiveJob
			}
		}
		return nil, fmt.Errorf("create job: %w", err)
	}

	return m.Get(ctx, input.ID)
}

func (m *Manager) Get(ctx context.Context, id string) (*Job, error) {
	job, err := scanJob(m.db.QueryRowContext(ctx, selectColumns+" WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get job: %w", err)
	}
	return job, nil
}

func (m *Manager) List(ctx context.Context, options ListOptions) ([]Job, error) {
	limit := options.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}

	query := strings.Builder{}
	query.WriteString(selectColumns)
	query.WriteString(" WHERE 1 = 1")
	args := make([]any, 0, 4)

	if options.Active != nil {
		if *options.Active {
			query.WriteString(" AND state IN (?, ?)")
		} else {
			query.WriteString(" AND state NOT IN (?, ?)")
		}
		args = append(args, StateQueued, StateRunning)
	}
	if options.TargetID != "" {
		query.WriteString(" AND target_id = ?")
		args = append(args, options.TargetID)
	}
	if options.Type != "" {
		query.WriteString(" AND type = ?")
		args = append(args, options.Type)
	}
	query.WriteString(" ORDER BY CASE WHEN state IN ('queued', 'running') THEN 0 ELSE 1 END, created_at DESC, id DESC LIMIT ?")
	args = append(args, limit)

	rows, err := m.db.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	defer rows.Close()

	result := make([]Job, 0)
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, fmt.Errorf("scan job: %w", err)
		}
		result = append(result, *job)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	return result, nil
}

func (m *Manager) CountActive(ctx context.Context) (int, error) {
	var count int
	if err := m.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM jobs WHERE state IN (?, ?)", StateQueued, StateRunning,
	).Scan(&count); err != nil {
		return 0, fmt.Errorf("count active jobs: %w", err)
	}
	return count, nil
}

func (m *Manager) HasActiveLock(ctx context.Context, lockKey string) (bool, error) {
	if lockKey == "" {
		return false, nil
	}
	var count int
	if err := m.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM jobs WHERE lock_key = ? AND state IN (?, ?)",
		lockKey, StateQueued, StateRunning,
	).Scan(&count); err != nil {
		return false, fmt.Errorf("check active job lock: %w", err)
	}
	return count > 0, nil
}

func (m *Manager) Start(ctx context.Context, id string) error {
	result, err := m.db.ExecContext(ctx, `
		UPDATE jobs
		SET state = ?, started_at = datetime('now'), updated_at = datetime('now')
		WHERE id = ? AND state = ? AND cancel_requested = 0`,
		StateRunning, id, StateQueued,
	)
	return m.transitionResult(ctx, id, result, err, "start")
}

func (m *Manager) UpdateProgress(ctx context.Context, id, stage string, progress int, message string) error {
	if progress < 0 || progress > 100 {
		return ErrInvalidProgress
	}
	result, err := m.db.ExecContext(ctx, `
		UPDATE jobs
		SET stage = ?, progress = ?, message = ?, updated_at = datetime('now')
		WHERE id = ? AND state = ? AND cancel_requested = 0`,
		stage, progress, message, id, StateRunning,
	)
	return m.transitionResult(ctx, id, result, err, "update progress")
}

// EnterCritical atomically makes a running job non-cancelable before a
// state-changing operation that must run to completion.
func (m *Manager) EnterCritical(ctx context.Context, id, stage string, progress int, message string) error {
	if progress < 0 || progress > 100 {
		return ErrInvalidProgress
	}
	result, err := m.db.ExecContext(ctx, `
		UPDATE jobs
		SET cancelable = 0, stage = ?, progress = ?, message = ?, updated_at = datetime('now')
		WHERE id = ? AND state = ? AND cancel_requested = 0 AND cancelable = 1`,
		stage, progress, message, id, StateRunning,
	)
	return m.transitionResult(ctx, id, result, err, "enter critical section")
}

func (m *Manager) Succeed(ctx context.Context, id, message string) error {
	result, err := m.db.ExecContext(ctx, `
		UPDATE jobs
		SET state = ?, progress = 100, message = ?, error = '',
			finished_at = datetime('now'), updated_at = datetime('now')
		WHERE id = ? AND state = ?`,
		StateSucceeded, message, id, StateRunning,
	)
	return m.transitionResult(ctx, id, result, err, "succeed")
}

func (m *Manager) Fail(ctx context.Context, id, errorMessage string) error {
	result, err := m.db.ExecContext(ctx, `
		UPDATE jobs
		SET state = ?, error = ?, finished_at = datetime('now'), updated_at = datetime('now')
		WHERE id = ? AND state = ?`,
		StateFailed, errorMessage, id, StateRunning,
	)
	return m.transitionResult(ctx, id, result, err, "fail")
}

func (m *Manager) RequestCancel(ctx context.Context, id string) error {
	result, err := m.db.ExecContext(ctx, `
		UPDATE jobs
		SET cancel_requested = 1,
			state = CASE WHEN state = ? THEN ? ELSE state END,
			finished_at = CASE WHEN state = ? THEN datetime('now') ELSE finished_at END,
			updated_at = datetime('now')
		WHERE id = ? AND state IN (?, ?) AND cancelable = 1`,
		StateQueued, StateCanceled, StateQueued, id, StateQueued, StateRunning,
	)
	return m.transitionResult(ctx, id, result, err, "request cancel")
}

func (m *Manager) Cancel(ctx context.Context, id string) (*Job, error) {
	if err := m.RequestCancel(ctx, id); err != nil {
		return nil, err
	}
	m.mu.Lock()
	cancel := m.cancels[id]
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return m.Get(ctx, id)
}

func (m *Manager) MarkCanceled(ctx context.Context, id, message string) error {
	result, err := m.db.ExecContext(ctx, `
		UPDATE jobs
		SET state = ?, message = ?, finished_at = datetime('now'), updated_at = datetime('now')
		WHERE id = ? AND state = ? AND cancel_requested = 1`,
		StateCanceled, message, id, StateRunning,
	)
	return m.transitionResult(ctx, id, result, err, "mark canceled")
}

func (m *Manager) InterruptActive(ctx context.Context) (int64, error) {
	result, err := m.db.ExecContext(ctx, `
		UPDATE jobs
		SET state = ?, error = CASE WHEN error = '' THEN 'interrupted by application restart' ELSE error END,
			finished_at = datetime('now'), updated_at = datetime('now')
		WHERE state IN (?, ?)`,
		StateInterrupted, StateQueued, StateRunning,
	)
	if err != nil {
		return 0, fmt.Errorf("interrupt active jobs: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count interrupted jobs: %w", err)
	}
	return count, nil
}

func (m *Manager) Run(parent context.Context, id, successMessage string, work func(context.Context) error) (runErr error) {
	if err := m.Start(context.Background(), id); err != nil {
		return err
	}
	return m.Execute(parent, id, successMessage, work)
}

// Execute runs work for a job that has already transitioned to running.
func (m *Manager) Execute(parent context.Context, id, successMessage string, work func(context.Context) error) (runErr error) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	m.mu.Lock()
	m.cancels[id] = cancel
	m.mu.Unlock()
	job, err := m.Get(context.Background(), id)
	if err != nil {
		cancel()
		m.mu.Lock()
		delete(m.cancels, id)
		m.mu.Unlock()
		return err
	}
	if job.State != StateRunning {
		cancel()
		m.mu.Lock()
		delete(m.cancels, id)
		m.mu.Unlock()
		return ErrInvalidTransition
	}
	if job.CancelRequested {
		cancel()
	}
	defer func() {
		cancel()
		m.mu.Lock()
		delete(m.cancels, id)
		m.mu.Unlock()
		if recovered := recover(); recovered != nil {
			runErr = fmt.Errorf("job panicked: %v", recovered)
			_ = m.Fail(context.Background(), id, runErr.Error())
		}
	}()

	if err := work(ctx); err != nil {
		job, getErr := m.Get(context.Background(), id)
		if getErr == nil && job.CancelRequested && errors.Is(err, context.Canceled) {
			if cancelErr := m.MarkCanceled(context.Background(), id, "canceled by user"); cancelErr != nil {
				return fmt.Errorf("mark canceled job after %v: %w", err, cancelErr)
			}
			return err
		}
		if failErr := m.Fail(context.Background(), id, err.Error()); failErr != nil {
			return fmt.Errorf("fail job after %v: %w", err, failErr)
		}
		return err
	}
	if err := m.Succeed(context.Background(), id, successMessage); err != nil {
		return err
	}
	return nil
}

func (m *Manager) transitionResult(ctx context.Context, id string, result sql.Result, err error, operation string) error {
	if err != nil {
		return fmt.Errorf("%s job: %w", operation, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s job: %w", operation, err)
	}
	if affected > 0 {
		return nil
	}

	var exists int
	err = m.db.QueryRowContext(ctx, "SELECT 1 FROM jobs WHERE id = ?", id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("check job after %s: %w", operation, err)
	}
	return ErrInvalidTransition
}

const selectColumns = `SELECT
	id, type, target_id, state, stage, progress, message, error, lock_key,
	cancel_requested, cancelable, created_at, started_at, finished_at, updated_at
	FROM jobs`

type scanner interface {
	Scan(dest ...any) error
}

func scanJob(row scanner) (*Job, error) {
	var (
		job        Job
		cancelFlag int
		cancelable int
		startedAt  sql.NullString
		finishedAt sql.NullString
	)
	if err := row.Scan(
		&job.ID, &job.Type, &job.TargetID, &job.State, &job.Stage, &job.Progress,
		&job.Message, &job.Error, &job.LockKey, &cancelFlag, &cancelable, &job.CreatedAt,
		&startedAt, &finishedAt, &job.UpdatedAt,
	); err != nil {
		return nil, err
	}
	job.CancelRequested = cancelFlag != 0
	job.Cancelable = cancelable != 0
	if startedAt.Valid {
		job.StartedAt = &startedAt.String
	}
	if finishedAt.Valid {
		job.FinishedAt = &finishedAt.String
	}
	return &job, nil
}

func isUniqueConstraint(err error) bool {
	var sqliteErr *sqlite.Error
	return errors.As(err, &sqliteErr) && sqliteErr.Code() == 2067
}

func newID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate job id: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}
