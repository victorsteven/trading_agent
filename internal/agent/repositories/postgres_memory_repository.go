package agentrepositories

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // PostgreSQL driver for database/sql

	"trading_agent/internal/entities"
)

const postgresSchema = `
CREATE TABLE IF NOT EXISTS runs (
	id            BIGSERIAL PRIMARY KEY,
	agent         TEXT NOT NULL,
	time          TIMESTAMPTZ NOT NULL,
	model         TEXT NOT NULL,
	dry_run       BOOLEAN NOT NULL,
	nav           DOUBLE PRECISION NOT NULL,
	summary       TEXT NOT NULL,
	stop_reason   TEXT NOT NULL,
	actions       JSONB NOT NULL,
	input_tokens  BIGINT NOT NULL,
	output_tokens BIGINT NOT NULL,
	created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS notes (
	id         BIGSERIAL PRIMARY KEY,
	agent      TEXT NOT NULL,
	time       TIMESTAMPTZ NOT NULL,
	topic      TEXT NOT NULL,
	text       TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);`

// PostgresMemoryRepository keeps the agents' memory in a PostgreSQL database.
// It behaves like MemoryRepository, which keeps it in a SQLite file.
type PostgresMemoryRepository struct{ db *sql.DB }

// NewPostgresMemoryRepository connects to the database at the given URL, for
// example postgres://user:password@host:5432/name, and creates the tables if
// they are missing.
func NewPostgresMemoryRepository(ctx context.Context, url string) (*PostgresMemoryRepository, error) {
	db, err := sql.Open("pgx", url)
	if err != nil {
		return nil, fmt.Errorf("memory: open the database: %w", err)
	}
	// A run uses the database briefly and a few agents share it.
	db.SetMaxOpenConns(4)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, postgresSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("memory: connect and create tables: %w", err)
	}
	return &PostgresMemoryRepository{db: db}, nil
}

// Close closes the connections.
func (r *PostgresMemoryRepository) Close() error { return r.db.Close() }

// SaveRun stores the record of a run.
func (r *PostgresMemoryRepository) SaveRun(ctx context.Context, run entities.AgentRun) error {
	if len(run.Actions) == 0 {
		run.Actions = json.RawMessage("[]")
	}
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO runs (agent, time, model, dry_run, nav, summary, stop_reason, actions, input_tokens, output_tokens)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9, $10)`,
		run.Agent, run.Time.UTC(), run.Model, run.DryRun, run.NAV, run.Summary, run.StopReason, string(run.Actions), run.InputTokens, run.OutputTokens)
	return err
}

// RecentRuns returns the latest n runs of one agent, newest first.
func (r *PostgresMemoryRepository) RecentRuns(ctx context.Context, agent string, n int) ([]entities.AgentRun, error) {
	return r.queryRuns(ctx, `WHERE agent = $1 ORDER BY id DESC LIMIT $2`, agent, n)
}

// RunsBetween returns the runs of all agents with a time in [from, to),
// oldest first.
func (r *PostgresMemoryRepository) RunsBetween(ctx context.Context, from, to time.Time) ([]entities.AgentRun, error) {
	return r.queryRuns(ctx, `WHERE time >= $1 AND time < $2 ORDER BY id`, from.UTC(), to.UTC())
}

// SearchRuns returns the runs of one agent whose summary or actions contain
// the text, newest first. The match ignores case.
func (r *PostgresMemoryRepository) SearchRuns(ctx context.Context, agent, text string, limit int) ([]entities.AgentRun, error) {
	like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text) + "%"
	return r.queryRuns(ctx,
		`WHERE agent = $1 AND (summary ILIKE $2 ESCAPE '\' OR actions::text ILIKE $2 ESCAPE '\') ORDER BY id DESC LIMIT $3`,
		agent, like, limit)
}

func (r *PostgresMemoryRepository) queryRuns(ctx context.Context, tail string, args ...any) ([]entities.AgentRun, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT id, agent, time, model, dry_run, nav, summary, stop_reason, actions::text, input_tokens, output_tokens FROM runs `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []entities.AgentRun
	for rows.Next() {
		var run entities.AgentRun
		var actions string
		if err := rows.Scan(&run.ID, &run.Agent, &run.Time, &run.Model, &run.DryRun, &run.NAV, &run.Summary, &run.StopReason, &actions, &run.InputTokens, &run.OutputTokens); err != nil {
			return nil, err
		}
		run.Time = run.Time.UTC()
		run.Actions = json.RawMessage(actions)
		out = append(out, run)
	}
	return out, rows.Err()
}

// AddNote stores a note of one agent and returns its ID. It returns
// entities.ErrNoteLimit when the agent already has entities.MaxNotes notes.
func (r *PostgresMemoryRepository) AddNote(ctx context.Context, agent string, at time.Time, topic, text string) (int64, error) {
	topic, text = strings.TrimSpace(topic), strings.TrimSpace(text)
	if text == "" {
		return 0, errors.New("memory: the note is empty")
	}
	if len([]rune(text)) > entities.MaxNoteLength {
		return 0, fmt.Errorf("memory: the note is longer than %d characters", entities.MaxNoteLength)
	}
	// The count and the insert are one statement, so two writers cannot
	// both take the last free place.
	var id int64
	err := r.db.QueryRowContext(ctx,
		`INSERT INTO notes (agent, time, topic, text)
		 SELECT $1, $2, $3, $4 WHERE (SELECT COUNT(*) FROM notes WHERE agent = $1) < $5
		 RETURNING id`,
		agent, at.UTC(), topic, text, entities.MaxNotes).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, entities.ErrNoteLimit
	}
	return id, err
}

// Notes returns the notes of one agent, newest first.
func (r *PostgresMemoryRepository) Notes(ctx context.Context, agent string) ([]entities.Note, error) {
	return r.queryNotes(ctx, `WHERE agent = $1 ORDER BY id DESC`, agent)
}

// AllNotes returns the notes of every agent, grouped by agent, newest first.
func (r *PostgresMemoryRepository) AllNotes(ctx context.Context) ([]entities.Note, error) {
	return r.queryNotes(ctx, `ORDER BY agent, id DESC`)
}

func (r *PostgresMemoryRepository) queryNotes(ctx context.Context, tail string, args ...any) ([]entities.Note, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, agent, time, topic, text FROM notes `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []entities.Note
	for rows.Next() {
		var n entities.Note
		if err := rows.Scan(&n.ID, &n.Agent, &n.Time, &n.Topic, &n.Text); err != nil {
			return nil, err
		}
		n.Time = n.Time.UTC()
		out = append(out, n)
	}
	return out, rows.Err()
}

// DeleteNote removes a note of one agent. It reports whether the note existed.
func (r *PostgresMemoryRepository) DeleteNote(ctx context.Context, agent string, id int64) (bool, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM notes WHERE id = $1 AND agent = $2`, id, agent)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Empty reports whether the database holds no runs and no notes.
func (r *PostgresMemoryRepository) Empty(ctx context.Context) (bool, error) {
	var n int
	err := r.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM runs) + (SELECT COUNT(*) FROM notes)`).Scan(&n)
	return n == 0, err
}

// Import copies runs and notes from another store, keeping their IDs. It is
// meant for moving an existing memory into an empty database, and does it in
// one transaction: either everything is copied or nothing.
func (r *PostgresMemoryRepository) Import(ctx context.Context, runs []entities.AgentRun, notes []entities.Note) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, run := range runs {
		if len(run.Actions) == 0 {
			run.Actions = json.RawMessage("[]")
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO runs (id, agent, time, model, dry_run, nav, summary, stop_reason, actions, input_tokens, output_tokens)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10, $11)`,
			run.ID, run.Agent, run.Time.UTC(), run.Model, run.DryRun, run.NAV, run.Summary, run.StopReason, string(run.Actions), run.InputTokens, run.OutputTokens); err != nil {
			return fmt.Errorf("copy run %d: %w", run.ID, err)
		}
	}
	for _, n := range notes {
		if _, err := tx.ExecContext(ctx, `INSERT INTO notes (id, agent, time, topic, text) VALUES ($1, $2, $3, $4, $5)`,
			n.ID, n.Agent, n.Time.UTC(), n.Topic, n.Text); err != nil {
			return fmt.Errorf("copy note %d: %w", n.ID, err)
		}
	}
	// New rows must get IDs after the copied ones.
	for _, table := range []string{"runs", "notes"} {
		if _, err := tx.ExecContext(ctx, `SELECT setval(pg_get_serial_sequence('`+table+`', 'id'), COALESCE((SELECT MAX(id) FROM `+table+`), 0) + 1, false)`); err != nil {
			return err
		}
	}
	return tx.Commit()
}
