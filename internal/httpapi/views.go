package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"slo-clickhouse/internal/query"
	"slo-clickhouse/internal/slo"
)

// QueryService computes SLO views (query.Service).
type QueryService interface {
	// Summary returns one SLO's summary as of asOf (zero = now).
	Summary(ctx context.Context, id uuid.UUID, asOf time.Time) (query.Summary, error)
	// SummaryAll returns every SLO's summary as of asOf (zero = now).
	SummaryAll(ctx context.Context, asOf time.Time) (query.SummaryList, error)
	// Timeseries returns one SLO's chart data.
	Timeseries(ctx context.Context, id uuid.UUID, req query.TimeseriesRequest) (query.Timeseries, error)
}

// CodeNotSupportedYet marks views of SLO variants that are not implemented
// yet (timeslices budgeting, calendar-aligned windows until Phase 6).
const CodeNotSupportedYet = slo.CodeNotSupportedYet

// viewHandlers serves the summary and timeseries views.
type viewHandlers struct {
	svc    QueryService
	logger *slog.Logger
}

func (h viewHandlers) register(mux *http.ServeMux) {
	// The literal /slos/summary is more specific than /slos/{id}, so ServeMux
	// routes it here regardless of registration order.
	mux.HandleFunc("GET "+APIPrefix+"/slos/summary", h.summaryAll)
	mux.HandleFunc("GET "+APIPrefix+"/slos/{id}/summary", h.summary)
	mux.HandleFunc("GET "+APIPrefix+"/slos/{id}/timeseries", h.timeseries)
}

func (h viewHandlers) summaryAll(w http.ResponseWriter, r *http.Request) {
	asOf, ok := queryTime(w, r, "asOf")
	if !ok {
		return
	}
	out, err := h.svc.SummaryAll(r.Context(), asOf)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if out.Items == nil {
		out.Items = []query.Summary{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (h viewHandlers) summary(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	asOf, ok := queryTime(w, r, "asOf")
	if !ok {
		return
	}
	out, err := h.svc.Summary(r.Context(), id, asOf)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h viewHandlers) timeseries(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req query.TimeseriesRequest
	if req.From, ok = queryTime(w, r, "from"); !ok {
		return
	}
	if req.To, ok = queryTime(w, r, "to"); !ok {
		return
	}
	if !req.From.IsZero() && !req.To.IsZero() && !req.From.Before(req.To) {
		badParam(w, "from", query.CodeInvalidRange, "from must be before to")
		return
	}
	if s := r.URL.Query().Get("step"); s != "" {
		step, err := query.ParseStep(s)
		if err != nil {
			badParam(w, "step", query.CodeInvalidValue, err.Error())
			return
		}
		req.Step = step
	}
	out, err := h.svc.Timeseries(r.Context(), id, req)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if out.Points == nil {
		out.Points = []query.Point{}
	}
	writeJSON(w, http.StatusOK, out)
}

// queryTime parses an optional RFC 3339 query parameter; absent or empty is
// the zero time. A malformed value writes a 400.
func queryTime(w http.ResponseWriter, r *http.Request, name string) (time.Time, bool) {
	s := r.URL.Query().Get(name)
	if s == "" {
		return time.Time{}, true
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		badParam(w, name, query.CodeInvalidValue, name+" must be an RFC 3339 timestamp, e.g. 2026-12-11T17:00:00Z")
		return time.Time{}, false
	}
	return t.UTC(), true
}

// badParam writes a 400 for an invalid query parameter, with the parameter as
// a field error.
func badParam(w http.ResponseWriter, field, code, message string) {
	writeError(w, http.StatusBadRequest, CodeBadRequest, message,
		[]slo.FieldError{{Field: field, Code: code, Message: message}})
}

// fail maps query errors: invalid parameters → 400, unknown SLO → 404,
// unsupported SLO variant → 422 not_supported_yet, anything else → 500.
func (h viewHandlers) fail(w http.ResponseWriter, r *http.Request, err error) {
	var pe *query.ParamError
	switch {
	case errors.As(err, &pe):
		badParam(w, pe.Field, pe.Code, pe.Message)
	case errors.Is(err, slo.ErrNotFound):
		writeError(w, http.StatusNotFound, CodeNotFound, "SLO not found", nil)
	case errors.Is(err, query.ErrNotSupportedYet):
		writeError(w, http.StatusUnprocessableEntity, CodeNotSupportedYet, err.Error(), nil)
	case errors.Is(err, context.Canceled):
		h.logger.Debug("request cancelled", slog.String("request_id", RequestID(r.Context())))
	default:
		h.logger.Error("view request failed",
			slog.String("request_id", RequestID(r.Context())),
			slog.String("method", r.Method), slog.String("path", r.URL.Path), slog.Any("err", err))
		writeError(w, http.StatusInternalServerError, CodeInternal, "internal error", nil)
	}
}
