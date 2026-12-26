package agentrepositories

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	tradingagent "trading_agent"
	"trading_agent/internal/entities"
	"trading_agent/pkg/migrations"
)

// postgresForTest returns a repository on an empty database. The tests need
// a PostgreSQL database they may wipe: set TEST_DATABASE_URL to run them.
func postgresForTest(t *testing.T) *PostgresMemoryRepository {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	if err := migrations.Up(context.Background(), tradingagent.Migrations, url); err != nil {
		t.Fatal(err)
	}
	r, err := NewPostgresMemoryRepository(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.db.Exec(`TRUNCATE runs, notes, trades RESTART IDENTITY`); err != nil {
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

func TestPostgresSaveTradesFollowsTheBroker(t *testing.T) {
	ctx := context.Background()
	r := postgresForTest(t)
	opened := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	type row struct {
		agent, side, status     string
		units, entry            float64
		stop, firstStop, target *float64
		exit, result            *float64
		closedAt                *time.Time
	}
	read := func(id string) row {
		t.Helper()
		var got row
		err := r.db.QueryRow(`SELECT agent, side, status, units, entry_price, stop_loss, initial_stop_loss, take_profit, exit_price, realized_pl, closed_at
			FROM trades WHERE account_id = '001' AND broker_trade_id = $1`, id).
			Scan(&got.agent, &got.side, &got.status, &got.units, &got.entry, &got.stop, &got.firstStop, &got.target, &got.exit, &got.result, &got.closedAt)
		if err != nil {
			t.Fatalf("trade %s: %v", id, err)
		}
		return got
	}
	is := func(p *float64, want float64) bool { return p != nil && *p == want }

	// A short trade opens with a stop-loss and no take-profit.
	trade := entities.Trade{ID: "7", Instrument: "EUR_USD", Units: -1000, Price: 1.17, StopLoss: 1.18, OpenTime: opened, Tag: "claude"}
	if err := r.SaveTrades(ctx, "001", []entities.Trade{trade}); err != nil {
		t.Fatal(err)
	}
	if got := read("7"); got.agent != "claude" || got.side != "short" || got.status != "open" || got.units != 1000 || got.entry != 1.17 ||
		!is(got.stop, 1.18) || !is(got.firstStop, 1.18) || got.target != nil || got.exit != nil || got.result != nil || got.closedAt != nil {
		t.Fatalf("new open trade = %+v", got)
	}

	// The stop-loss moves: the current one follows, the first one stays.
	trade.StopLoss = 1.175
	if err := r.SaveTrades(ctx, "001", []entities.Trade{trade}); err != nil {
		t.Fatal(err)
	}
	if got := read("7"); !is(got.stop, 1.175) || !is(got.firstStop, 1.18) || got.status != "open" {
		t.Fatalf("after the stop moved = %+v", got)
	}

	// The broker closes it and no longer reports its orders: the last
	// stop-loss stays and the result is filled in.
	closed := trade
	closed.StopLoss, closed.ClosePrice, closed.RealizedPL, closed.CloseTime = 0, 1.175, -5.5, opened.Add(3*time.Hour)
	if err := r.SaveTrades(ctx, "001", []entities.Trade{closed}); err != nil {
		t.Fatal(err)
	}
	if got := read("7"); got.status != "closed" || !is(got.stop, 1.175) || !is(got.exit, 1.175) || !is(got.result, -5.5) ||
		got.closedAt == nil || !got.closedAt.Equal(opened.Add(3*time.Hour)) {
		t.Fatalf("after the close = %+v", got)
	}

	// A closed trade is final, and saving again adds no second row. The same
	// trade ID on another account is another trade.
	closed.RealizedPL = 99
	if err := r.SaveTrades(ctx, "001", []entities.Trade{closed}); err != nil {
		t.Fatal(err)
	}
	if err := r.SaveTrades(ctx, "002", []entities.Trade{trade}); err != nil {
		t.Fatal(err)
	}
	if got := read("7"); !is(got.result, -5.5) {
		t.Errorf("a closed trade changed: %+v", got)
	}
	var rows int
	if err := r.db.QueryRow(`SELECT COUNT(*) FROM trades`).Scan(&rows); err != nil || rows != 2 {
		t.Errorf("trades holds %d rows, err = %v; want 2, one per account", rows, err)
	}
}
