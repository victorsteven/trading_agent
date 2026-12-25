package oanda

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"trading_agent/internal/entities"
)

func TestHistoryPagesAndDropsTheOpenBar(t *testing.T) {
	start := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	const total = 7 // hourly bars on the server; the last one is still open
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		from, err := time.Parse(time.RFC3339, r.URL.Query().Get("from"))
		if err != nil {
			t.Errorf("bad from parameter: %v", err)
		}
		var candles []map[string]any
		for i := range total {
			at := start.Add(time.Duration(i) * time.Hour)
			if at.Before(from) || len(candles) == 3 { // pages of 3
				continue
			}
			candles = append(candles, map[string]any{
				"complete": i < total-1, "volume": 1, "time": at.Format(time.RFC3339Nano),
				"mid": map[string]string{"o": "1.1", "h": "1.2", "l": "1.0", "c": "1.15"},
			})
		}
		json.NewEncoder(w).Encode(map[string]any{"candles": candles})
	}))
	defer srv.Close()

	got, err := NewWithBaseURL(srv.URL, "t").History(context.Background(), "EUR_USD", "H1", start, start.Add(100*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != total-1 {
		t.Fatalf("got %d candles, want %d", len(got), total-1)
	}
	for i, c := range got {
		if !c.Time.Equal(start.Add(time.Duration(i) * time.Hour)) {
			t.Errorf("candle %d has time %v: missing or repeated bar", i, c.Time)
		}
	}
	if got[0].Close != 1.15 || got[0].High != 1.2 {
		t.Errorf("prices not parsed: %+v", got[0])
	}
	if requests != 3 {
		t.Errorf("made %d requests, want 3", requests)
	}
}

func TestErrorResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"errorMessage":"Insufficient authorization to perform request."}`))
	}))
	defer srv.Close()

	c := NewWithBaseURL(srv.URL, "bad")
	c.retryWait = time.Millisecond
	_, err := c.AccountIDs(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 401 || apiErr.Message != "Insufficient authorization to perform request." {
		t.Errorf("got %v", err)
	}
}

func TestCancelledOrderIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{"orderCancelTransaction":{"reason":"MARKET_HALTED"}}`))
	}))
	defer srv.Close()

	_, err := NewWithBaseURL(srv.URL, "t").MarketOrder(context.Background(), "001", entities.OrderRequest{Instrument: "EUR_USD", Units: 100, StopLoss: 1.09, PricePrecision: 5})
	if err == nil || err.Error() != "oanda: order not filled: MARKET_HALTED" {
		t.Errorf("got %v", err)
	}
}

func TestReadIsRetriedAndOrderIsNot(t *testing.T) {
	calls := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls[r.Method]++
		if calls[r.Method] == 1 {
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		w.Write([]byte(`{"accounts":[{"id":"001"}]}`))
	}))
	defer srv.Close()
	c := NewWithBaseURL(srv.URL, "t")
	c.retryWait = time.Millisecond

	if ids, err := c.AccountIDs(context.Background()); err != nil || len(ids) != 1 || calls["GET"] != 2 {
		t.Errorf("read: ids=%v err=%v calls=%d; want success on the second try", ids, err, calls["GET"])
	}
	_, err := c.MarketOrder(context.Background(), "001", entities.OrderRequest{Instrument: "EUR_USD", Units: 100, StopLoss: 1.09})
	if err == nil || calls["POST"] != 1 {
		t.Errorf("order: err=%v calls=%d; want one failed call and no retry", err, calls["POST"])
	}
}
