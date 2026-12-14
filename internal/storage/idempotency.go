package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

var ErrIdempotencyCapacity = errors.New("IDEMPOTENCY_CAPACITY_REACHED")

type IdempotencyRecord struct {
	RequestHash string
	Status      string
	Response    string
	ExpiresAt   int64
}

// ReserveIdempotency atomically claims a request key before its side effect runs.
// Existing in-progress rows are returned so callers can avoid replaying an
// operation whose outcome may be uncertain after a process restart.
func (s *Store) ReserveIdempotency(ctx context.Context, keyHash, requestHash string, expiresAt int64, maxRecords int) (IdempotencyRecord, bool, error) {
	if maxRecords <= 0 {
		maxRecords = 512
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return IdempotencyRecord{}, false, err
	}
	defer tx.Rollback()

	now := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, "DELETE FROM idempotency_records WHERE expires_at <= ?", now); err != nil {
		return IdempotencyRecord{}, false, err
	}
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM idempotency_records").Scan(&count); err != nil {
		return IdempotencyRecord{}, false, err
	}
	var existing IdempotencyRecord
	err = tx.QueryRowContext(ctx, "SELECT request_hash, status, response_json, expires_at FROM idempotency_records WHERE key_hash = ?", keyHash).Scan(
		&existing.RequestHash, &existing.Status, &existing.Response, &existing.ExpiresAt,
	)
	if err == nil {
		if commitErr := tx.Commit(); commitErr != nil {
			return IdempotencyRecord{}, false, commitErr
		}
		return existing, false, nil
	}
	if err != sql.ErrNoRows {
		return IdempotencyRecord{}, false, err
	}
	if count >= maxRecords {
		return IdempotencyRecord{}, false, ErrIdempotencyCapacity
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO idempotency_records(key_hash, request_hash, status, response_json, expires_at, updated_at) VALUES(?, ?, 'in_progress', '', ?, ?)", keyHash, requestHash, expiresAt, now); err != nil {
		return IdempotencyRecord{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return IdempotencyRecord{}, false, err
	}
	return IdempotencyRecord{RequestHash: requestHash, Status: "in_progress", ExpiresAt: expiresAt}, true, nil
}

func (s *Store) CompleteIdempotency(ctx context.Context, keyHash, requestHash string, payload any, expiresAt int64) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, "UPDATE idempotency_records SET status = 'completed', response_json = ?, expires_at = ?, updated_at = ? WHERE key_hash = ? AND request_hash = ? AND status = 'in_progress'", string(raw), expiresAt, time.Now().Unix(), keyHash, requestHash)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errors.New("IDEMPOTENCY_RESERVATION_LOST")
	}
	return nil
}

func (s *Store) DeleteIdempotency(ctx context.Context, keyHash, requestHash string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM idempotency_records WHERE key_hash = ? AND request_hash = ? AND status = 'in_progress'", keyHash, requestHash)
	return err
}
