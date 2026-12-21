package storage

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

type Task struct {
	ID        int64  `json:"id"`
	Kind      string `json:"kind"`      // magnet | ed2k | http | extract
	SourceURI string `json:"source_uri"`
	Identity  string `json:"identity"`  // normalized dedup key (info_hash or link identity)
	Title     string `json:"title"`
	Status    string `json:"status"`    // queued | running | paused | done | failed | canceled
	Stage     string `json:"stage"`     // offline_submit | offline_poll | extract_poll | local_extract | done
	Detail    string `json:"detail"`
	TargetCID string `json:"target_cid"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

func (s *Store) FindActiveTaskByIdentity(ctx context.Context, identity string) (*Task, error) {
	if identity == "" {
		return nil, nil
	}
	var t Task
	err := s.db.QueryRowContext(ctx,
		`SELECT id, kind, source_uri, identity, title, status, stage, detail, target_cid, created_at, updated_at
		 FROM tasks WHERE identity = ? AND status NOT IN ('canceled', 'failed')
		 ORDER BY id DESC LIMIT 1`,
		identity,
	).Scan(&t.ID, &t.Kind, &t.SourceURI, &t.Identity, &t.Title, &t.Status, &t.Stage, &t.Detail, &t.TargetCID, &t.CreatedAt, &t.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *Store) CreateTask(ctx context.Context, t Task) (Task, error) {
	now := time.Now().Unix()
	if t.CreatedAt == 0 {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO tasks(kind, source_uri, identity, title, status, stage, detail, target_cid, created_at, updated_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.Kind, t.SourceURI, t.Identity, t.Title, t.Status, t.Stage, t.Detail, t.TargetCID, t.CreatedAt, t.UpdatedAt,
	)
	if err != nil {
		return t, err
	}
	t.ID, _ = res.LastInsertId()
	return t, nil
}

func (s *Store) GetTask(ctx context.Context, id int64) (*Task, error) {
	var t Task
	err := s.db.QueryRowContext(ctx,
		`SELECT id, kind, source_uri, identity, title, status, stage, detail, target_cid, created_at, updated_at
		 FROM tasks WHERE id = ?`,
		id,
	).Scan(&t.ID, &t.Kind, &t.SourceURI, &t.Identity, &t.Title, &t.Status, &t.Stage, &t.Detail, &t.TargetCID, &t.CreatedAt, &t.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *Store) UpdateTaskStatus(ctx context.Context, id int64, status, stage, detail string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE tasks SET status = ?, stage = ?, detail = ?, updated_at = ? WHERE id = ?`,
		status, stage, detail, time.Now().Unix(), id,
	)
	return err
}

func (s *Store) UpdateTaskTargetCID(ctx context.Context, id int64, targetCID string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE tasks SET target_cid = ?, updated_at = ? WHERE id = ?`,
		strings.TrimSpace(targetCID), time.Now().Unix(), id,
	)
	return err
}

// TransitionTaskStatus atomically updates a task only if its current status is in allowedFrom.
// Returns true if the row was updated, false if the task was missing or in another status.
func (s *Store) TransitionTaskStatus(ctx context.Context, id int64, allowedFrom []string, status, stage, detail string) (bool, error) {
	if len(allowedFrom) == 0 {
		return false, nil
	}
	placeholders := strings.TrimRight(strings.Repeat("?,", len(allowedFrom)), ",")
	args := make([]any, 0, 5+len(allowedFrom))
	args = append(args, status, stage, detail, time.Now().Unix(), id)
	for _, st := range allowedFrom {
		args = append(args, st)
	}
	query := fmt.Sprintf(`UPDATE tasks SET status = ?, stage = ?, detail = ?, updated_at = ? WHERE id = ? AND status IN (%s)`, placeholders)
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Store) ListTasks(ctx context.Context, limit int) ([]Task, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, kind, source_uri, identity, title, status, stage, detail, target_cid, created_at, updated_at
		 FROM tasks ORDER BY id DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Task, 0, limit)
	for rows.Next() {
		var t Task
		if err := rows.Scan(&t.ID, &t.Kind, &t.SourceURI, &t.Identity, &t.Title, &t.Status, &t.Stage, &t.Detail, &t.TargetCID, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) ListActiveOfflineTasks(ctx context.Context) ([]Task, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, kind, source_uri, identity, title, status, stage, detail, target_cid, created_at, updated_at
		 FROM tasks WHERE status = 'running' AND stage IN ('offline_poll', 'extract_poll') AND identity != '' ORDER BY id ASC LIMIT 500`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		var t Task
		if err := rows.Scan(&t.ID, &t.Kind, &t.SourceURI, &t.Identity, &t.Title, &t.Status, &t.Stage, &t.Detail, &t.TargetCID, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// FailOrphanedLocalExtractTasks marks any queued/running local_extract tasks as failed after a restart.
func (s *Store) FailOrphanedLocalExtractTasks(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE tasks SET status = 'failed', detail = '服务重启导致本地解压中断，请按需重新提交', updated_at = ?
		 WHERE status IN ('queued', 'running') AND stage = 'local_extract'`,
		time.Now().Unix(),
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) ClearTasks(ctx context.Context, scope string) (int64, error) {
	var q string
	if scope == "all" {
		q = `DELETE FROM tasks`
	} else {
		q = `DELETE FROM tasks WHERE status IN ('done', 'canceled', 'failed')`
	}
	res, err := s.db.ExecContext(ctx, q)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (s *Store) ListRetryableTasks(ctx context.Context) ([]Task, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, kind, source_uri, identity, title, status, stage, detail, target_cid, created_at, updated_at
		 FROM tasks
		 WHERE status IN ('failed', 'paused')
		   AND (kind IN ('magnet', 'ed2k', 'http', 'https', 'ftp') OR (kind = 'extract' AND stage IN ('cloud_extract_queue', 'extract_poll')))
		 ORDER BY id ASC LIMIT 100`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		var t Task
		if err := rows.Scan(&t.ID, &t.Kind, &t.SourceURI, &t.Identity, &t.Title, &t.Status, &t.Stage, &t.Detail, &t.TargetCID, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) MigrateArchivedTaskStages(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE tasks SET stage = 'done', updated_at = ? WHERE stage = 'archived'`, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) CountActiveExtractTasks(ctx context.Context) (active int, queued int) {
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE kind = 'extract' AND status = 'running'`).Scan(&active)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE kind = 'extract' AND status = 'queued'`).Scan(&queued)
	return active, queued
}

// FindActiveCloudExtractByPickcode checks whether a cloud extract task for the given pickcode
// is already queued or running (used for deduplication across Bark/manual/offline triggers).
func (s *Store) FindActiveCloudExtractByPickcode(ctx context.Context, pickcode string) (*Task, error) {
	return s.findCloudExtractByPickcode(ctx, pickcode, false)
}

// FindCompletedOrActiveCloudExtractByPickcode checks whether a cloud extract task for the given pickcode
// is queued, running, or already completed (used by automatic triggers like Bark/offline chain).
func (s *Store) FindCompletedOrActiveCloudExtractByPickcode(ctx context.Context, pickcode string) (*Task, error) {
	return s.findCloudExtractByPickcode(ctx, pickcode, true)
}

func (s *Store) findCloudExtractByPickcode(ctx context.Context, pickcode string, includeDone bool) (*Task, error) {
	pickcode = strings.TrimSpace(pickcode)
	if pickcode == "" {
		return nil, nil
	}
	statusClause := "status IN ('queued', 'running') AND stage IN ('cloud_extract_queue', 'extract_poll')"
	if includeDone {
		statusClause = "status IN ('queued', 'running', 'done') AND stage IN ('cloud_extract_queue', 'extract_poll', 'done')"
	}
	var t Task
	err := s.db.QueryRowContext(ctx,
		`SELECT id, kind, source_uri, identity, title, status, stage, detail, target_cid, created_at, updated_at
		 FROM tasks
		 WHERE kind = 'extract'
		   AND `+statusClause+`
		   AND (source_uri = ? OR source_uri LIKE ? ESCAPE '\')
		 ORDER BY id DESC LIMIT 1`,
		pickcode, escapeLike(pickcode)+"|%",
	).Scan(&t.ID, &t.Kind, &t.SourceURI, &t.Identity, &t.Title, &t.Status, &t.Stage, &t.Detail, &t.TargetCID, &t.CreatedAt, &t.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// HasRunningCloudExtractTask reports whether a 115 cloud extraction is currently active in extract_poll.
func (s *Store) HasRunningCloudExtractTask(ctx context.Context) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM tasks WHERE kind = 'extract' AND status = 'running' AND stage = 'extract_poll' LIMIT 1`,
	).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// NextQueuedCloudExtractTask returns the oldest queued 115 cloud extract task in FIFO order.
func (s *Store) NextQueuedCloudExtractTask(ctx context.Context) (*Task, error) {
	var t Task
	err := s.db.QueryRowContext(ctx,
		`SELECT id, kind, source_uri, identity, title, status, stage, detail, target_cid, created_at, updated_at
		 FROM tasks
		 WHERE kind = 'extract' AND status = 'queued' AND stage = 'cloud_extract_queue'
		 ORDER BY id ASC LIMIT 1`,
	).Scan(&t.ID, &t.Kind, &t.SourceURI, &t.Identity, &t.Title, &t.Status, &t.Stage, &t.Detail, &t.TargetCID, &t.CreatedAt, &t.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// ActivateCloudExtractTask atomically transitions a claimed cloud_extract_queue task into extract_poll
// with its 115 extract_id, resolved source metadata, and resolved target CID.
func (s *Store) ActivateCloudExtractTask(ctx context.Context, id int64, identity, sourceURI, targetCID, detail string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE tasks
		 SET identity = ?, source_uri = ?, target_cid = ?, status = 'running', stage = 'extract_poll', detail = ?, updated_at = ?
		 WHERE id = ? AND status = 'running' AND stage = 'cloud_extract_queue'`,
		identity, sourceURI, targetCID, detail, time.Now().Unix(), id,
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// RequeueCloudExtractTask atomically resets a failed/paused cloud extract task back to the FIFO queue.
func (s *Store) RequeueCloudExtractTask(ctx context.Context, id int64, detail string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE tasks
		 SET status = 'queued', stage = 'cloud_extract_queue', identity = '', detail = ?, updated_at = ?
		 WHERE id = ? AND kind = 'extract' AND status IN ('failed', 'paused') AND stage IN ('cloud_extract_queue', 'extract_poll')`,
		detail, time.Now().Unix(), id,
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// RequeueOrphanedCloudExtractSubmissions restores cloud_extract_queue tasks that were mid-submission
// when the server stopped back to queued so they are retried in FIFO order after restart.
func (s *Store) RequeueOrphanedCloudExtractSubmissions(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE tasks
		 SET status = 'queued', detail = '服务重启后已重新排队，等待 115 云端依次解压', updated_at = ?
		 WHERE status = 'running' AND stage = 'cloud_extract_queue'`,
		time.Now().Unix(),
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
