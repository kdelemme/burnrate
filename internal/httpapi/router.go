// Package httpapi is the REST/JSON API: router, middleware, handlers and the
// uniform error body.
package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"
)

// APIPrefix is the prefix of every versioned API route. /healthz and /readyz
// are served unprefixed.
const APIPrefix = "/api/v1"

// Deps are the router's dependencies. Later phases add services here (queries,
// alerting) and register their routes in NewRouter.
type Deps struct {
	Logger *slog.Logger
	// Ready reports whether downstream dependencies (ClickHouse) are reachable.
	// Nil means always ready.
	Ready func(ctx context.Context) error
	// CORSOrigins are allowed browser origins (the Vite dev server in dev).
	CORSOrigins []string
	// ReadyTimeout bounds the readiness check (default 2s).
	ReadyTimeout time.Duration
	// SLOs serves /api/v1/slos. Nil leaves the routes unregistered.
	SLOs SLOService
	// Rollup adds status.rollup to SLO responses and serves
	// POST /api/v1/slos/{id}/backfill. Nil omits both.
	Rollup RollupControl
	// Views serves GET /api/v1/slos/summary, /slos/{id}/summary and
	// /slos/{id}/timeseries. Nil leaves the routes unregistered.
	Views QueryService
}

// NewRouter builds the HTTP handler with its middleware chain:
// request ID → access log → panic recovery → CORS → routes.
func NewRouter(deps Deps) http.Handler {
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	if deps.ReadyTimeout == 0 {
		deps.ReadyTimeout = 2 * time.Second
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealthz)
	mux.HandleFunc("GET /readyz", handleReadyz(deps))

	// Versioned API routes.
	if deps.SLOs != nil {
		sloHandlers{svc: deps.SLOs, rollup: deps.Rollup, logger: deps.Logger}.register(mux)
	}
	if deps.Views != nil {
		viewHandlers{svc: deps.Views, logger: deps.Logger}.register(mux)
	}

	// Unknown API paths get the uniform JSON error instead of the mux's
	// plain-text 404.
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, CodeNotFound, "route not found", nil)
	})

	return chain(mux,
		requestID,
		accessLog(deps.Logger),
		recoverer(deps.Logger),
		cors(deps.CORSOrigins),
	)
}

func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func handleReadyz(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if deps.Ready != nil {
			ctx, cancel := context.WithTimeout(r.Context(), deps.ReadyTimeout)
			defer cancel()
			if err := deps.Ready(ctx); err != nil {
				deps.Logger.Warn("readiness check failed", slog.Any("err", err))
				writeError(w, http.StatusServiceUnavailable, CodeUnavailable, "clickhouse unavailable", nil)
				return
			}
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	}
}
