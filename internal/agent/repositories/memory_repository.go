// Package agentrepositories stores the agents' long-term memory: a small
// SQLite database with the history of their runs and the notes each one
// writes for itself. Every run and note belongs to one agent, by name.
package agentrepositories

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver, no C compiler needed

	"trading_agent/internal/entities"
)

const schema = `
CREATE TABLE IF NOT EXISTS runs (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	agent         TEXT NOT NULL DEFAULT 'claude',
	time          TEXT NOT NULL,
	model         TEXT NOT NULL,
	dry_run       INTEGER NOT NULL,
	nav           REAL NOT NULL,
	summary       TEXT NOT NULL,
	stop_reason   TEXT NOT NULL,
	actions       TEXT NOT NULL,
	input_tokens  INTEGER NOT NULL,
	output_tokens INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS notes (
	id    INTEGER PRIMARY KEY AUTOINCREMENT,
	agent TEXT NOT NULL DEFAULT 'claude',
	time  TEXT NOT NULL,
	topic TEXT NOT NULL,
	text  TEXT NOT NULL
);`

// MemoryRepository is the database.
type MemoryRepository struct{ db *sql.DB }

// NewMemoryRepository opens the database file and creates the tables if they are missing.
func NewMemoryRepository(path string) (*MemoryRepository, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("memory: open %s: %w", path, err)
	}
	// One connection: SQLite allows one writer. Agents that run at the same
	// time take turns on it.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("memory: create tables in %s: %w", path, err)
	}
	// A database from before there was more than one agent has no agent
	// column: everything in it belongs to Claude.
	for _, table := range []string{"runs", "notes"} {
		if err := addAgentColumn(db, table); err != nil {
			db.Close()
			return nil, fmt.Errorf("memory: upgrade %s in %s: %w", table, path, err)
		}
	}
	return &MemoryRepository{db: db}, nil
}

func addAgentColumn(db *sql.DB, table string) error {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = 'agent'`, table).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	_, err := db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN agent TEXT NOT NULL DEFAULT 'claude'`)
	return err
}

// Close closes the database.
func (r *MemoryRepository) Close() error { return r.db.Close() }

const timeFormat = time.RFC3339

// SaveRun stores the record of a run.
func (r *MemoryRepository) SaveRun(ctx context.Context, run entities.AgentRun) error {
	if len(run.Actions) == 0 {
		run.Actions = json.RawMessage("[]")
	}
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO runs (agent, time, model, dry_run, nav, summary, stop_reason, actions, input_tokens, output_tokens)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.Agent, run.Time.UTC().Format(timeFormat), run.Model, run.DryRun, run.NAV, run.Summary, run.StopReason, string(run.Actions), run.InputTokens, run.OutputTokens)
	return err
}

// RecentRuns returns the latest n runs of one agent, newest first.
func (r *MemoryRepository) RecentRuns(ctx context.Context, agent string, n int) ([]entities.AgentRun, error) {
	return r.queryRuns(ctx, `WHERE agent = ? ORDER BY id DESC LIMIT ?`, agent, n)
}

// RunsBetween returns the runs of all agents with a time in [from, to),
// oldest first.
func (r *MemoryRepository) RunsBetween(ctx context.Context, from, to time.Time) ([]entities.AgentRun, error) {
	return r.queryRuns(ctx, `WHERE time >= ? AND time < ? ORDER BY id`, from.UTC().Format(timeFormat), to.UTC().Format(timeFormat))
}

func (r *MemoryRepository) queryRuns(ctx context.Context, tail string, args ...any) ([]entities.AgentRun, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, agent, time, model, dry_run, nav, summary, stop_reason, actions, input_tokens, output_tokens FROM runs `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []entities.AgentRun
	for rows.Next() {
		var run entities.AgentRun
		var at, actions string
		if err := rows.Scan(&run.ID, &run.Agent, &at, &run.Model, &run.DryRun, &run.NAV, &run.Summary, &run.StopReason, &actions, &run.InputTokens, &run.OutputTokens); err != nil {
			return nil, err
		}
		run.Time, _ = time.Parse(timeFormat, at)
		run.Actions = json.RawMessage(actions)
		out = append(out, run)
	}
	return out, rows.Err()
}

// AddNote stores a note of one agent and returns its ID. It returns entities.ErrNoteLimit
// when the agent already has MaxNotes notes.
func (r *MemoryRepository) AddNote(ctx context.Context, agent string, at time.Time, topic, text string) (int64, error) {
	topic, text = strings.TrimSpace(topic), strings.TrimSpace(text)
	if text == "" {
		return 0, errors.New("memory: the note is empty")
	}
	if len([]rune(text)) > entities.MaxNoteLength {
		return 0, fmt.Errorf("memory: the note is longer than %d characters", entities.MaxNoteLength)
	}
	var count int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM notes WHERE agent = ?`, agent).Scan(&count); err != nil {
		return 0, err
	}
	if count >= entities.MaxNotes {
		return 0, entities.ErrNoteLimit
	}
	res, err := r.db.ExecContext(ctx, `INSERT INTO notes (agent, time, topic, text) VALUES (?, ?, ?, ?)`, agent, at.UTC().Format(timeFormat), topic, text)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// Notes returns the notes of one agent, newest first.
func (r *MemoryRepository) Notes(ctx context.Context, agent string) ([]entities.Note, error) {
	return r.queryNotes(ctx, `WHERE agent = ? ORDER BY id DESC`, agent)
}

// AllNotes returns the notes of every agent, grouped by agent, newest first.
func (r *MemoryRepository) AllNotes(ctx context.Context) ([]entities.Note, error) {
	return r.queryNotes(ctx, `ORDER BY agent, id DESC`)
}

func (r *MemoryRepository) queryNotes(ctx context.Context, tail string, args ...any) ([]entities.Note, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, agent, time, topic, text FROM notes `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []entities.Note
	for rows.Next() {
		var n entities.Note
		var at string
		if err := rows.Scan(&n.ID, &n.Agent, &at, &n.Topic, &n.Text); err != nil {
			return nil, err
		}
		n.Time, _ = time.Parse(timeFormat, at)
		out = append(out, n)
	}
	return out, rows.Err()
}

// DeleteNote removes a note of one agent. It reports whether the note existed.
func (r *MemoryRepository) DeleteNote(ctx context.Context, agent string, id int64) (bool, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM notes WHERE id = ? AND agent = ?`, id, agent)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SearchRuns returns the runs of one agent whose summary or actions contain
// the text, newest first. The match ignores case.
func (r *MemoryRepository) SearchRuns(ctx context.Context, agent, text string, limit int) ([]entities.AgentRun, error) {
	like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text) + "%"
	return r.queryRuns(ctx, `WHERE agent = ? AND (summary LIKE ? ESCAPE '\' OR actions LIKE ? ESCAPE '\') ORDER BY id DESC LIMIT ?`, agent, like, like, limit)
}
