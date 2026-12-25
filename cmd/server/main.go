// Command server is the cloud entry point of the trading agent. A scheduler
// (Vercel Cron) calls GET /api/agent, and each call runs one decision cycle
// of every configured agent.
package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"log"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"trading_agent/cmd/bootstrap"
	agentservices "trading_agent/internal/agent/services"
)

// runTimeout keeps one run inside the function time limit of the host.
const runTimeout = 270 * time.Second

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent", agentHandler(logger))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte("trading_agent agent. Runs are started by the scheduler.\n"))
	})
	port := os.Getenv("PORT")
	if port == "" {
		port = "3000"
	}
	log.Fatal(http.ListenAndServe(":"+port, mux))
}

func agentHandler(logger *slog.Logger) http.HandlerFunc {
	// One run at a time: a duplicate scheduler call must not trade twice.
	var running sync.Mutex
	return func(w http.ResponseWriter, r *http.Request) {
		reply := func(status int, v any) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(v)
		}
		// Vercel Cron sends "Authorization: Bearer $CRON_SECRET".
		secret := os.Getenv("CRON_SECRET")
		got := r.Header.Get("Authorization")
		if secret == "" || subtle.ConstantTimeCompare([]byte(got), []byte("Bearer "+secret)) != 1 {
			reply(http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		if !running.TryLock() {
			reply(http.StatusConflict, map[string]string{"error": "a run is already in progress"})
			return
		}
		defer running.Unlock()

		ctx, cancel := context.WithTimeout(r.Context(), runTimeout)
		defer cancel()
		deps, err := bootstrap.Connect(ctx)
		if err != nil {
			logger.Error("agent start failed", "err", err)
			reply(http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		dryRun := r.URL.Query().Get("dry_run") == "1" || os.Getenv("AGENT_DRY_RUN") == "true"
		memory, err := deps.Memory()
		if err != nil {
			logger.Error("agent memory failed", "err", err)
			reply(http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		if memory != nil {
			defer memory.Close()
		}
		agents, err := deps.Agents(memory, dryRun, logger)
		if err != nil {
			logger.Error("agent start failed", "err", err)
			reply(http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		reports, err := agentservices.RunAll(ctx, agents...)
		if err != nil {
			logger.Error("agent run failed", "err", err, "reports", reports)
			reply(http.StatusInternalServerError, map[string]any{"error": err.Error(), "reports": reports})
			return
		}
		logger.Info("agent run finished", "reports", reports)
		reply(http.StatusOK, reports)
	}
}
