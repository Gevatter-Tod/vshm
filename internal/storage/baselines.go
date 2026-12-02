package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Gevatter-Tod/vshm/internal/model"
)

// GetCheckBaseline returns the learned expected HTTP status code for checkID.
// found is false when no baseline has been learned yet.
func (s *SQLiteStore) GetCheckBaseline(ctx context.Context, checkID string) (status int, found bool, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx,
			`SELECT expected_status FROM check_baselines WHERE check_id = ?`, checkID).Scan(&status)
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return 0, false, nil
	case err != nil:
		return 0, false, fmt.Errorf("get check baseline: %w", err)
	}
	return status, true, nil
}

// SetCheckBaseline stores the learned expected status code for checkID,
// replacing any previous baseline while keeping the original learned_at.
func (s *SQLiteStore) SetCheckBaseline(ctx context.Context, checkID string, status int) error {
	now := formatTime(s.clock.Now())
	err := s.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO check_baselines (check_id, expected_status, learned_at, updated_at)
			 VALUES (?, ?, ?, ?)
			 ON CONFLICT(check_id) DO UPDATE SET
			   expected_status = excluded.expected_status,
			   updated_at = excluded.updated_at`,
			checkID, status, now, now)
		return err
	})
	if err != nil {
		return fmt.Errorf("set check baseline: %w", err)
	}
	return nil
}

// DeleteCheckBaseline removes the learned baseline for checkID (re-learn/reset).
// found reports whether a baseline existed.
func (s *SQLiteStore) DeleteCheckBaseline(ctx context.Context, checkID string) (found bool, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM check_baselines WHERE check_id = ?`, checkID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		found = n > 0
		return err
	})
	if err != nil {
		return false, fmt.Errorf("delete check baseline: %w", err)
	}
	return found, nil
}

// ListCheckBaselines returns all learned baselines ordered by check_id.
func (s *SQLiteStore) ListCheckBaselines(ctx context.Context) ([]model.CheckBaseline, error) {
	var out []model.CheckBaseline
	err := s.tx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx,
			`SELECT check_id, expected_status, learned_at, updated_at FROM check_baselines ORDER BY check_id`)
		if err != nil {
			return fmt.Errorf("query check baselines: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var b model.CheckBaseline
			var learnedAt, updatedAt string
			if err := rows.Scan(&b.CheckID, &b.ExpectedStatus, &learnedAt, &updatedAt); err != nil {
				return fmt.Errorf("scan check baseline: %w", err)
			}
			if b.LearnedAt, err = parseTime(learnedAt); err != nil {
				return fmt.Errorf("parse baseline learned_at: %w", err)
			}
			if b.UpdatedAt, err = parseTime(updatedAt); err != nil {
				return fmt.Errorf("parse baseline updated_at: %w", err)
			}
			out = append(out, b)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("list check baselines: %w", err)
	}
	return out, nil
}
