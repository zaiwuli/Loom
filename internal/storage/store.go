package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const maxEventLogs = 5000

// Store wraps a single low-memory SQLite WAL database plus AES-256-GCM sealing for secrets.
type Store struct {
	db     *sql.DB
	sealer *Sealer
}

func Open(dbPath string) (*Store, error) {
	dsn := dbPath + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)&_pragma=cache_size(-2000)&_pragma=mmap_size(0)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	keyPath := filepath.Join(filepath.Dir(dbPath), "secret.key")
	secretKey := strings.TrimSpace(os.Getenv("LOOM_SECRET_KEY"))
	if secretKey == "" {
		secretKey = strings.TrimSpace(os.Getenv("ZHIJI_SECRET_KEY"))
	}
	sealer, err := NewSealer(keyPath, secretKey)
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init sealer: %w", err)
	}

	s := &Store{db: db, sealer: sealer}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func (s *Store) SealString(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	return s.sealer.Seal(plain)
}

func (s *Store) OpenString(encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	return s.sealer.Open(encoded)
}

func (s *Store) migrate() error {
	var userVer int
	_ = s.db.QueryRow(`PRAGMA user_version`).Scan(&userVer)

	stmts := []string{
		`CREATE TABLE IF NOT EXISTS kv_settings (
			key TEXT PRIMARY KEY,
			value_json TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS event_logs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			topic TEXT NOT NULL,
			level TEXT NOT NULL,
			message TEXT NOT NULL,
			created_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS tasks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			kind TEXT NOT NULL,
			source_uri TEXT NOT NULL,
			identity TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'queued',
			stage TEXT NOT NULL DEFAULT 'offline_submit',
			detail TEXT NOT NULL DEFAULT '',
			target_cid TEXT NOT NULL DEFAULT '0',
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_tasks_active_identity ON tasks(identity) WHERE identity != '' AND status NOT IN ('canceled', 'failed');`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_kind_status_stage ON tasks(kind, status, stage, id);`,
		`CREATE TABLE IF NOT EXISTS idempotency_records (
			key_hash TEXT PRIMARY KEY,
			request_hash TEXT NOT NULL,
			status TEXT NOT NULL,
			response_json TEXT NOT NULL DEFAULT '',
			expires_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_idempotency_expires_at ON idempotency_records(expires_at);`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	}
	if userVer < 3 {
		if _, err := s.db.Exec(`PRAGMA user_version = 3`); err != nil {
			return fmt.Errorf("migrate user_version: %w", err)
		}
	}
	return nil
}

func (s *Store) GetJSON(ctx context.Context, key string, dst any) (bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value_json FROM kv_settings WHERE key = ?`, key).Scan(&raw)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), dst)
}

func (s *Store) SetJSON(ctx context.Context, key string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO kv_settings(key, value_json, updated_at) VALUES(?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json, updated_at=excluded.updated_at`,
		key, string(raw), time.Now().Unix(),
	)
	return err
}

func (s *Store) DeleteKey(ctx context.Context, key string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM kv_settings WHERE key = ?`, key)
	return err
}

func (s *Store) DeleteKeysByPrefix(ctx context.Context, prefix string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM kv_settings WHERE key LIKE ? ESCAPE '\'`, escapeLike(prefix)+"%")
	return err
}

func (s *Store) AppendLog(ctx context.Context, topic, level, msg string) {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO event_logs(topic, level, message, created_at) VALUES(?, ?, ?, ?)`, topic, level, msg, time.Now().Unix()); err != nil {
		log.Printf("loom append_log failed (%s/%s): %v", topic, level, err)
	}
}

func (s *Store) PruneLogs(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM event_logs WHERE id <= (SELECT COALESCE(MAX(id), 0) - ? FROM event_logs)`, maxEventLogs)
	return err
}

type LogEntry struct {
	ID        int64  `json:"id"`
	Topic     string `json:"topic"`
	Level     string `json:"level"`
	Message   string `json:"message"`
	CreatedAt int64  `json:"created_at"`
}

func (s *Store) ListLogs(ctx context.Context, limit int) ([]LogEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, topic, level, message, created_at FROM event_logs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]LogEntry, 0, limit)
	for rows.Next() {
		var e LogEntry
		if err := rows.Scan(&e.ID, &e.Topic, &e.Level, &e.Message, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) ClearLogs(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM event_logs`)
	return err
}
