// Package checkpointsqlite stores the latest checkpoint per job in a local SQLite file.
package checkpointsqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	"custom-harness/internal/harness"
	_ "modernc.org/sqlite"
)

type Store struct{ db *sql.DB }

var _ harness.CheckpointStore = (*Store)(nil)

func Open(ctx context.Context, path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("empty checkpoint path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// Checkpoints contain raw prompts and tool output.
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: "_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS harness_checkpoints (
 job_id TEXT PRIMARY KEY NOT NULL, step_seq INTEGER NOT NULL, payload BLOB NOT NULL
 )`)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize checkpoints: %w", err)
	}
	return &Store{db}, nil
}
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Save(ctx context.Context, c harness.Checkpoint) error {
	data, err := c.MarshalBinary()
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO harness_checkpoints(job_id,step_seq,payload)
 VALUES(?,?,?) ON CONFLICT(job_id) DO UPDATE SET step_seq=excluded.step_seq,payload=excluded.payload
 WHERE (excluded.step_seq>=harness_checkpoints.step_seq AND
 ? > COALESCE(json_extract(CAST(harness_checkpoints.payload AS TEXT),'$.Revision'),harness_checkpoints.step_seq))
 OR (? AND excluded.payload=harness_checkpoints.payload)`, c.JobID(), c.StepSeq(), data, c.Revision(), c.InFlight() == nil)
	if err != nil {
		return fmt.Errorf("save checkpoint: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return harness.ErrCheckpointConflict
	}
	return nil
}

func (s *Store) Load(ctx context.Context, id string) (harness.Checkpoint, error) {
	var data []byte
	var seq int
	err := s.db.QueryRowContext(ctx, "SELECT step_seq,payload FROM harness_checkpoints WHERE job_id=?", id).Scan(&seq, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return harness.Checkpoint{}, harness.ErrCheckpointNotFound
	}
	if err != nil {
		return harness.Checkpoint{}, fmt.Errorf("load checkpoint: %w", err)
	}
	c, err := harness.DecodeCheckpoint(data)
	if err != nil {
		return harness.Checkpoint{}, err
	}
	if c.JobID() != id || c.StepSeq() != seq {
		return harness.Checkpoint{}, errors.New("checkpoint identity mismatch")
	}
	return c, nil
}
