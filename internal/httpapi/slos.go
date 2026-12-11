package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"slo-clickhouse/internal/slo"
)

// SLOService is the definitions service used by the SLO handlers
// (slo.Service).
type SLOService interface {
	Create(ctx context.Context, in slo.SLO) (slo.SLO, error)
	Update(ctx context.Context, id uuid.UUID, in slo.SLO) (slo.SLO, error)
	Delete(ctx context.Context, id uuid.UUID) error
	Get(ctx context.Context, id uuid.UUID) (slo.SLO, error)
	List(ctx context.Context) ([]slo.SLO, error)
	ValidateIndicator(ctx context.Context, ind slo.Indicator) (slo.PreviewResult, error)
}

// maxBodyBytes bounds request bodies.
const maxBodyBytes = 1 << 20

// sloList is the GET /slos response.
type sloList struct {
	Items []slo.SLO `json:"items"`
}

// sloHandlers serves /api/v1/slos.
type sloHandlers struct {
	svc    SLOService
	logger *slog.Logger
}

func (h sloHandlers) register(mux *http.ServeMux) {
	mux.HandleFunc("GET "+APIPrefix+"/slos", h.list)
	mux.HandleFunc("POST "+APIPrefix+"/slos", h.create)
	mux.HandleFunc("POST "+APIPrefix+"/slos/validate", h.validate)
	mux.HandleFunc("GET "+APIPrefix+"/slos/{id}", h.get)
	mux.HandleFunc("PUT "+APIPrefix+"/slos/{id}", h.update)
	mux.HandleFunc("DELETE "+APIPrefix+"/slos/{id}", h.delete)
}

func (h sloHandlers) list(w http.ResponseWriter, r *http.Request) {
	items, err := h.svc.List(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if items == nil {
		items = []slo.SLO{}
	}
	writeJSON(w, http.StatusOK, sloList{Items: items})
}

func (h sloHandlers) create(w http.ResponseWriter, r *http.Request) {
	var in slo.SLO
	if !decodeJSON(w, r, &in) {
		return
	}
	out, err := h.svc.Create(r.Context(), in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Location", APIPrefix+"/slos/"+out.ID.String())
	writeJSON(w, http.StatusCreated, out)
}

func (h sloHandlers) get(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	out, err := h.svc.Get(r.Context(), id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h sloHandlers) update(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in slo.SLO
	if !decodeJSON(w, r, &in) {
		return
	}
	out, err := h.svc.Update(r.Context(), id, in)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h sloHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := h.svc.Delete(r.Context(), id); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// validate checks an indicator and previews its last-hour good/total. The
// body is the indicator object.
func (h sloHandlers) validate(w http.ResponseWriter, r *http.Request) {
	var ind slo.Indicator
	if !decodeJSON(w, r, &ind) {
		return
	}
	res, err := h.svc.ValidateIndicator(r.Context(), ind)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// fail maps service errors: validation → 422 with field errors, not found →
// 404, anything else → 500 (logged, not exposed).
func (h sloHandlers) fail(w http.ResponseWriter, r *http.Request, err error) {
	var ve *slo.ValidationError
	switch {
	case errors.As(err, &ve):
		writeError(w, http.StatusUnprocessableEntity, CodeValidation, "the SLO definition is invalid", ve.Fields)
	case errors.Is(err, slo.ErrNotFound):
		writeError(w, http.StatusNotFound, CodeNotFound, "SLO not found", nil)
	case errors.Is(err, context.Canceled):
		// Client went away; nothing useful to write.
		h.logger.Debug("request cancelled", slog.String("request_id", RequestID(r.Context())))
	default:
		h.logger.Error("slo request failed",
			slog.String("request_id", RequestID(r.Context())),
			slog.String("method", r.Method), slog.String("path", r.URL.Path), slog.Any("err", err))
		writeError(w, http.StatusInternalServerError, CodeInternal, "internal error", nil)
	}
}

// pathID parses the {id} path value. Malformed IDs cannot name an SLO, so
// they get the same 404 as unknown ones.
func pathID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, CodeNotFound, "SLO not found", nil)
		return uuid.Nil, false
	}
	return id, true
}

// decodeJSON decodes a single JSON value from the body into v and writes a
// 400 on malformed input. Unknown fields are ignored so clients can send back
// a fetched SLO, read-only fields included.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, CodeBadRequest, decodeErrorMessage(err), nil)
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, CodeBadRequest, "request body must contain a single JSON object", nil)
		return false
	}
	return true
}

func decodeErrorMessage(err error) string {
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	var maxErr *http.MaxBytesError
	switch {
	case errors.Is(err, io.EOF):
		return "request body is empty"
	case errors.As(err, &syntaxErr):
		return fmt.Sprintf("malformed JSON at offset %d", syntaxErr.Offset)
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "malformed JSON: unexpected end of body"
	case errors.As(err, &typeErr):
		if typeErr.Field != "" {
			return fmt.Sprintf("field %s must be a %s", typeErr.Field, typeErr.Type)
		}
		return fmt.Sprintf("request body must be a JSON %s", typeErr.Type)
	case errors.As(err, &maxErr):
		return fmt.Sprintf("request body exceeds %d bytes", maxErr.Limit)
	}
	return "malformed JSON: " + err.Error()
}
