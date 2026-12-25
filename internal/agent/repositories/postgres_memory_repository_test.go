package agentrepositories

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"trading_agent/internal/entities"
)

// postgresForTest returns a repository on an empty database. The tests need
// a PostgreSQL database they may wipe: set TEST_DATABASE_URL to run them.
func postgresForTest(t *testing.T) *PostgresMemoryRepository {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	r, err := NewPostgresMemoryRepository(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.db.Exec(`TRUNCATE runs, notes RESTART IDENTITY`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

func TestPostgresKeepsRunsAndNotesPerAgent(t *testing.T) {
	ctx := context.Background()
	r := postgresForTest(t)
	at := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)

	for i, summary := range []string{"Did nothing, EUR_USD is ranging.", "Opened long GBP_USD on a pullback."} {
		err := r.SaveRun(ctx, entities.AgentRun{Agent: "claude", Time: at.Add(time.Duration(i) * time.Hour), Model: "m", NAV: 10000.5, Summary: summary,
			StopReason: "end_turn", Actions: json.RawMessage(`[{"tool":"open_trade","input":{"reason":"100% sure"}}]`), InputTokens: 10, OutputTokens: 5})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := r.SaveRun(ctx, entities.AgentRun{Agent: "openai", Time: at, Summary: "openai looked at GBP_USD", StopReason: "end_turn"}); err != nil {
		t.Fatal(err)
	}

	runs, err := r.RecentRuns(ctx, "claude", 5)
	if err != nil || len(runs) != 2 || !strings.HasPrefix(runs[0].Summary, "Opened long") || !runs[1].Time.Equal(at) || runs[0].NAV != 10000.5 || runs[0].InputTokens != 10 {
		t.Fatalf("runs = %+v, err = %v; want 2 of claude, newest first", runs, err)
	}
	if acts := runs[0].ParsedActions(); len(acts) != 1 || acts[0].Tool != "open_trade" || acts[0].Reason() != "100% sure" {
		t.Errorf("actions did not survive: %s", runs[0].Actions)
	}
	if found, err := r.SearchRuns(ctx, "claude", "gbp_usd", 10); err != nil || len(found) != 1 || found[0].ID != runs[0].ID {
		t.Errorf("search = %+v, err = %v; want the GBP_USD run of claude only, ignoring case", found, err)
	}
	if found, _ := r.SearchRuns(ctx, "claude", "100% sure", 10); len(found) != 2 {
		t.Errorf("search inside the actions found %d runs; want 2", len(found))
	}
	if found, _ := r.SearchRuns(ctx, "claude", "1__% sure", 10); len(found) != 0 {
		t.Errorf("_ in the search text must match literally, got %d runs", len(found))
	}
	if all, _ := r.RunsBetween(ctx, at, at.Add(30*time.Minute)); len(all) != 2 {
		t.Errorf("RunsBetween = %d runs; want the two at 12:00, one per agent", len(all))
	}

	id, err := r.AddNote(ctx, "claude", at, " EUR_USD ", "Waiting for a daily close above 1.18.")
	if err != nil {
		t.Fatal(err)
	}
	if notes, _ := r.Notes(ctx, "claude"); len(notes) != 1 || notes[0].ID != id || notes[0].Topic != "EUR_USD" || !notes[0].Time.Equal(at) {
		t.Errorf("notes = %+v", notes)
	}
	if notes, _ := r.Notes(ctx, "openai"); len(notes) != 0 {
		t.Errorf("openai sees %d notes of claude", len(notes))
	}
	if ok, _ := r.DeleteNote(ctx, "openai", id); ok {
		t.Error("an agent must not delete another agent's note")
	}
	if ok, err := r.DeleteNote(ctx, "claude", id); err != nil || !ok {
		t.Errorf("delete: ok=%v err=%v", ok, err)
	}
	if ok, _ := r.DeleteNote(ctx, "claude", id); ok {
		t.Error("deleting a missing note must report false")
	}
}

func TestPostgresNoteLimits(t *testing.T) {
	ctx := context.Background()
	r := postgresForTest(t)
	if _, err := r.AddNote(ctx, "claude", time.Now(), "t", "  "); err == nil {
		t.Error("want an error for an empty note")
	}
	if _, err := r.AddNote(ctx, "claude", time.Now(), "t", strings.Repeat("x", entities.MaxNoteLength+1)); err == nil {
		t.Error("want an error for a note that is too long")
	}
	for range entities.MaxNotes {
		if _, err := r.AddNote(ctx, "claude", time.Now(), "t", "note"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.AddNote(ctx, "claude", time.Now(), "t", "one more"); !errors.Is(err, entities.ErrNoteLimit) {
		t.Errorf("want ErrNoteLimit, got %v", err)
	}
	if _, err := r.AddNote(ctx, "openai", time.Now(), "t", "mine"); err != nil {
		t.Errorf("the limit is per agent, got %v", err)
	}
}

func TestPostgresImportFromSQLite(t *testing.T) {
	ctx := context.Background()
	r := postgresForTest(t)
	source, err := NewMemoryRepository(filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	at := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	for i, agent := range []string{"claude", "openai", "claude"} {
		if err := source.SaveRun(ctx, entities.AgentRun{Agent: agent, Time: at.Add(time.Duration(i) * time.Hour), Model: "m", DryRun: i == 0, NAV: 100,
			Summary: "run " + agent, StopReason: "end_turn", Actions: json.RawMessage(`[{"tool":"close_trade"}]`), InputTokens: 7, OutputTokens: 3}); err != nil {
			t.Fatal(err)
		}
	}
	noteID, _ := source.AddNote(ctx, "claude", at, "topic", "an old note")

	runs, _ := source.RunsBetween(ctx, time.Time{}, at.AddDate(100, 0, 0))
	notes, _ := source.AllNotes(ctx)
	if len(runs) != 3 || len(notes) != 1 {
		t.Fatalf("source has %d runs, %d notes", len(runs), len(notes))
	}
	if empty, _ := r.Empty(ctx); !empty {
		t.Fatal("the target must start empty")
	}
	if err := r.Import(ctx, runs, notes); err != nil {
		t.Fatal(err)
	}
	if empty, _ := r.Empty(ctx); empty {
		t.Error("the target is still empty after the import")
	}

	got, _ := r.RunsBetween(ctx, time.Time{}, at.AddDate(100, 0, 0))
	if len(got) != 3 {
		t.Fatalf("copied %d runs; want 3", len(got))
	}
	for i := range got {
		w, g := runs[i], got[i]
		if g.ID != w.ID || g.Agent != w.Agent || !g.Time.Equal(w.Time) || g.DryRun != w.DryRun || g.NAV != w.NAV || g.Summary != w.Summary || g.InputTokens != w.InputTokens || len(g.ParsedActions()) != 1 {
			t.Errorf("run %d: got %+v, want %+v", i, g, w)
		}
	}
	if n, _ := r.Notes(ctx, "claude"); len(n) != 1 || n[0].ID != noteID || n[0].Text != "an old note" {
		t.Errorf("notes = %+v", n)
	}
	// New records continue after the copied IDs.
	if err := r.SaveRun(ctx, entities.AgentRun{Agent: "claude", Time: at, StopReason: "end_turn"}); err != nil {
		t.Fatalf("a run after the import: %v", err)
	}
	if id, err := r.AddNote(ctx, "claude", at, "t", "a new note"); err != nil || id <= noteID {
		t.Errorf("a note after the import: id=%d err=%v; want an id above %d", id, err, noteID)
	}
	if latest, _ := r.RecentRuns(ctx, "claude", 1); len(latest) != 1 || latest[0].ID != 4 {
		t.Errorf("the next run id = %+v; want 4", latest)
	}
}
