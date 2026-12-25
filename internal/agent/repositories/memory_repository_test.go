package agentrepositories

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"trading_agent/internal/entities"
)

func TestStoreKeepsRunsAndNotesAcrossReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "memory.db")
	at := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)

	s, err := NewMemoryRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	for i, summary := range []string{"Did nothing, EUR_USD is ranging.", "Opened long GBP_USD on a pullback."} {
		err := s.SaveRun(ctx, entities.AgentRun{Agent: "claude", Time: at.Add(time.Duration(i) * time.Hour), Model: "m", NAV: 10000, Summary: summary,
			StopReason: "end_turn", Actions: json.RawMessage(`[{"tool":"open_trade"}]`), InputTokens: 10, OutputTokens: 5})
		if err != nil {
			t.Fatal(err)
		}
	}
	id, err := s.AddNote(ctx, "claude", at, "EUR_USD", "Waiting for a daily close above 1.18 before any long.")
	if err != nil {
		t.Fatal(err)
	}
	s.Close()

	s, err = NewMemoryRepository(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	runs, err := s.RecentRuns(ctx, "claude", 5)
	if err != nil || len(runs) != 2 || !strings.HasPrefix(runs[0].Summary, "Opened long") || !runs[1].Time.Equal(at) {
		t.Fatalf("runs = %+v, err = %v; want 2, newest first", runs, err)
	}
	notes, err := s.Notes(ctx, "claude")
	if err != nil || len(notes) != 1 || notes[0].ID != id || notes[0].Topic != "EUR_USD" {
		t.Fatalf("notes = %+v, err = %v", notes, err)
	}

	found, err := s.SearchRuns(ctx, "claude", "gbp_usd", 10)
	if err != nil || len(found) != 1 || found[0].ID != runs[0].ID {
		t.Errorf("search = %+v, err = %v; want the GBP_USD run", found, err)
	}
	if found, _ := s.SearchRuns(ctx, "claude", "100%", 10); len(found) != 0 {
		t.Errorf("a %% in the search text must match literally, got %d runs", len(found))
	}

	if ok, err := s.DeleteNote(ctx, "claude", id); err != nil || !ok {
		t.Errorf("delete: ok=%v err=%v", ok, err)
	}
	if ok, _ := s.DeleteNote(ctx, "claude", id); ok {
		t.Error("deleting a missing note must report false")
	}
}

func TestNoteLimits(t *testing.T) {
	ctx := context.Background()
	s, err := NewMemoryRepository(filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.AddNote(ctx, "claude", time.Now(), "t", "  "); err == nil {
		t.Error("want an error for an empty note")
	}
	if _, err := s.AddNote(ctx, "claude", time.Now(), "t", strings.Repeat("x", entities.MaxNoteLength+1)); err == nil {
		t.Error("want an error for a note that is too long")
	}
	for range entities.MaxNotes {
		if _, err := s.AddNote(ctx, "claude", time.Now(), "t", "note"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.AddNote(ctx, "claude", time.Now(), "t", "one more"); !errors.Is(err, entities.ErrNoteLimit) {
		t.Errorf("want entities.ErrNoteLimit, got %v", err)
	}
	if _, err := s.AddNote(ctx, "openai", time.Now(), "t", "mine"); err != nil {
		t.Errorf("the limit is per agent, got %v", err)
	}
}

func TestEachAgentHasItsOwnMemory(t *testing.T) {
	ctx := context.Background()
	s, err := NewMemoryRepository(filepath.Join(t.TempDir(), "memory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	at := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	for _, agent := range []string{"claude", "openai"} {
		if err := s.SaveRun(ctx, entities.AgentRun{Agent: agent, Time: at, Summary: agent + " looked at EUR_USD", StopReason: "end_turn"}); err != nil {
			t.Fatal(err)
		}
	}
	id, err := s.AddNote(ctx, "claude", at, "t", "a note of claude")
	if err != nil {
		t.Fatal(err)
	}
	if runs, _ := s.RecentRuns(ctx, "openai", 5); len(runs) != 1 || runs[0].Agent != "openai" {
		t.Errorf("openai runs = %+v; want only its own", runs)
	}
	if runs, _ := s.SearchRuns(ctx, "openai", "EUR_USD", 5); len(runs) != 1 || runs[0].Agent != "openai" {
		t.Errorf("openai search = %+v; want only its own", runs)
	}
	if notes, _ := s.Notes(ctx, "openai"); len(notes) != 0 {
		t.Errorf("openai sees %d notes of claude", len(notes))
	}
	if ok, _ := s.DeleteNote(ctx, "openai", id); ok {
		t.Error("an agent must not delete another agent's note")
	}
	if all, _ := s.AllNotes(ctx); len(all) != 1 || all[0].Agent != "claude" {
		t.Errorf("all notes = %+v", all)
	}
	if runs, _ := s.RunsBetween(ctx, at, at.Add(time.Hour)); len(runs) != 2 {
		t.Errorf("RunsBetween = %d runs; want both agents", len(runs))
	}
}

func TestOpenUpgradesAnOldDatabase(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "memory.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// The tables as they were before agents had names.
	_, err = db.Exec(`
CREATE TABLE runs (id INTEGER PRIMARY KEY AUTOINCREMENT, time TEXT NOT NULL, model TEXT NOT NULL, dry_run INTEGER NOT NULL,
	nav REAL NOT NULL, summary TEXT NOT NULL, stop_reason TEXT NOT NULL, actions TEXT NOT NULL, input_tokens INTEGER NOT NULL, output_tokens INTEGER NOT NULL);
CREATE TABLE notes (id INTEGER PRIMARY KEY AUTOINCREMENT, time TEXT NOT NULL, topic TEXT NOT NULL, text TEXT NOT NULL);
INSERT INTO runs (time, model, dry_run, nav, summary, stop_reason, actions, input_tokens, output_tokens)
	VALUES ('2026-03-04T12:00:00Z', 'm', 0, 1, 'old run', 'end_turn', '[]', 1, 1);
INSERT INTO notes (time, topic, text) VALUES ('2026-03-04T12:00:00Z', 't', 'old note');`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()

	for range 2 { // the upgrade must be safe to repeat
		s, err := NewMemoryRepository(path)
		if err != nil {
			t.Fatal(err)
		}
		runs, _ := s.RecentRuns(ctx, "claude", 5)
		notes, _ := s.Notes(ctx, "claude")
		if len(runs) != 1 || runs[0].Summary != "old run" || len(notes) != 1 || notes[0].Text != "old note" {
			t.Fatalf("after upgrade: runs = %+v, notes = %+v; want the old records under claude", runs, notes)
		}
		s.Close()
	}
}
