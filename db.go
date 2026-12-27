package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Each room is one row: its State as JSON, plus the few columns that polling
// and the lobby need without decoding it.
const schema = `
CREATE TABLE IF NOT EXISTS rooms (
	code       TEXT PRIMARY KEY,
	version    INTEGER NOT NULL DEFAULT 1,
	state      TEXT NOT NULL,
	deadline   INTEGER NOT NULL DEFAULT 0,
	public     INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS rooms_updated ON rooms(updated_at);
`

const maxLiveRooms = 1000

var (
	ErrRoomNotFound = errors.New("room not found")
	ErrTooManyRooms = errors.New("too many active rooms")

	// errNoChange, returned from a Mutate callback, writes nothing and is not
	// reported as an error.
	errNoChange = errors.New("no change")
)

type Room struct {
	Code      string
	Version   int64
	Public    bool
	UpdatedAt int64
	State     *State

	// Quiet saves without bumping the version, so nobody's page is redrawn.
	// Used while people are typing.
	Quiet bool
}

// Store uses a single serialised writer (BEGIN IMMEDIATE) and a separate
// reader pool so polling never blocks on game actions.
type Store struct {
	w, r     *sql.DB
	maxRooms int
}

func OpenStore(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	w, err := sql.Open("sqlite", dsn+"&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	if _, err := w.Exec(schema); err != nil {
		w.Close()
		return nil, fmt.Errorf("create schema: %w", err)
	}
	r, err := sql.Open("sqlite", dsn)
	if err != nil {
		w.Close()
		return nil, err
	}
	r.SetMaxOpenConns(4)
	return &Store{w: w, r: r, maxRooms: maxLiveRooms}, nil
}

func (s *Store) Close() {
	s.w.Close()
	s.r.Close()
}

func (s *Store) CreateRoom(ctx context.Context, code string, st *State, public bool) error {
	blob, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM rooms`).Scan(&n); err != nil {
		return err
	}
	if n >= s.maxRooms {
		return ErrTooManyRooms
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO rooms(code, state, public, updated_at) VALUES (?,?,?,?)`,
		code, string(blob), public, time.Now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

const roomSelect = `SELECT code, version, public, updated_at, state FROM rooms `

func scanRoom(row interface{ Scan(...any) error }) (*Room, error) {
	rm := &Room{State: new(State)}
	var blob string
	err := row.Scan(&rm.Code, &rm.Version, &rm.Public, &rm.UpdatedAt, &blob)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrRoomNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(blob), rm.State); err != nil {
		return nil, fmt.Errorf("decode room %s: %w", rm.Code, err)
	}
	return rm, nil
}

func (s *Store) Room(ctx context.Context, code string) (*Room, error) {
	return scanRoom(s.r.QueryRowContext(ctx, roomSelect+`WHERE code=?`, code))
}

// Peek returns what a poll needs to decide whether anything changed.
func (s *Store) Peek(ctx context.Context, code string) (version, deadline int64, err error) {
	err = s.r.QueryRowContext(ctx, `SELECT version, deadline FROM rooms WHERE code=?`, code).Scan(&version, &deadline)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrRoomNotFound
	}
	return
}

// Mutate runs fn on the room inside one write transaction and saves the result.
func (s *Store) Mutate(ctx context.Context, code string, fn func(rm *Room) error) error {
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rm, err := scanRoom(tx.QueryRowContext(ctx, roomSelect+`WHERE code=?`, code))
	if err != nil {
		return err
	}
	if err := fn(rm); err != nil {
		if errors.Is(err, errNoChange) {
			return nil
		}
		return err
	}
	blob, err := json.Marshal(rm.State)
	if err != nil {
		return err
	}
	bump := 1
	if rm.Quiet {
		bump = 0
	}
	if _, err := tx.ExecContext(ctx, `UPDATE rooms SET state=?, deadline=?, public=?, version=version+?, updated_at=? WHERE code=?`,
		string(blob), rm.State.Deadline, rm.Public, bump, time.Now().Unix(), code); err != nil {
		return err
	}
	return tx.Commit()
}

// PublicRooms lists public rooms active since the given unix time.
func (s *Store) PublicRooms(ctx context.Context, since int64, limit int) ([]*Room, error) {
	rows, err := s.r.QueryContext(ctx, roomSelect+`WHERE public=1 AND updated_at>=? ORDER BY updated_at DESC, code LIMIT ?`, since, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Room
	for rows.Next() {
		rm, err := scanRoom(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rm)
	}
	return out, rows.Err()
}

func (s *Store) DeleteIdleRooms(ctx context.Context, maxIdle time.Duration) (int64, error) {
	res, err := s.w.ExecContext(ctx, `DELETE FROM rooms WHERE updated_at < ?`, time.Now().Add(-maxIdle).Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}
