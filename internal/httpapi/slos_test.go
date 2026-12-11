package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"slo-clickhouse/internal/slo"
)

// fakeSLOService records calls and returns canned results.
type fakeSLOService struct {
	items      map[uuid.UUID]slo.SLO
	validation *slo.ValidationError
	err        error
	preview    slo.PreviewResult
	gotInput   slo.SLO
	gotInd     slo.Indicator
}

func newFakeSLOService() *fakeSLOService {
	return &fakeSLOService{items: map[uuid.UUID]slo.SLO{}}
}

func (f *fakeSLOService) failure() error {
	if f.validation != nil {
		return f.validation
	}
	return f.err
}

func (f *fakeSLOService) Create(_ context.Context, in slo.SLO) (slo.SLO, error) {
	f.gotInput = in
	if err := f.failure(); err != nil {
		return slo.SLO{}, err
	}
	in.ID, in.Revision = uuid.MustParse("01900000-0000-7000-8000-000000000001"), 1
	in.CreatedAt = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	in.UpdatedAt = in.CreatedAt
	f.items[in.ID] = in
	return in, nil
}

func (f *fakeSLOService) Update(_ context.Context, id uuid.UUID, in slo.SLO) (slo.SLO, error) {
	f.gotInput = in
	if err := f.failure(); err != nil {
		return slo.SLO{}, err
	}
	old, ok := f.items[id]
	if !ok {
		return slo.SLO{}, slo.ErrNotFound
	}
	in.ID, in.Revision, in.CreatedAt = id, old.Revision, old.CreatedAt
	f.items[id] = in
	return in, nil
}

func (f *fakeSLOService) Delete(_ context.Context, id uuid.UUID) error {
	if f.err != nil {
		return f.err
	}
	if _, ok := f.items[id]; !ok {
		return slo.ErrNotFound
	}
	delete(f.items, id)
	return nil
}

func (f *fakeSLOService) Get(_ context.Context, id uuid.UUID) (slo.SLO, error) {
	if f.err != nil {
		return slo.SLO{}, f.err
	}
	s, ok := f.items[id]
	if !ok {
		return slo.SLO{}, slo.ErrNotFound
	}
	return s, nil
}

func (f *fakeSLOService) List(context.Context) ([]slo.SLO, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []slo.SLO
	for _, s := range f.items {
		out = append(out, s)
	}
	return out, nil
}

func (f *fakeSLOService) ValidateIndicator(_ context.Context, ind slo.Indicator) (slo.PreviewResult, error) {
	f.gotInd = ind
	if err := f.failure(); err != nil {
		return slo.PreviewResult{}, err
	}
	return f.preview, nil
}

func newSLORouter(svc SLOService) http.Handler {
	return NewRouter(Deps{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		SLOs:   svc,
	})
}

const docExample = `{
  "name": "API availability",
  "indicator": {
    "source": { "table": "logs.http_requests", "timestampField": "timestamp" },
    "filter": "service = 'api'",
    "good": "status < 500",
    "total": "1"
  },
  "objective": { "target": 0.999 },
  "timeWindow": { "type": "rolling", "duration": "30d" },
  "budgetingMethod": "occurrences"
}`

func request(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	req.Header.Set("Content-Type", "application/json")
	return do(t, h, req)
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

func TestCreateSLO(t *testing.T) {
	svc := newFakeSLOService()
	rec := request(t, newSLORouter(svc), http.MethodPost, APIPrefix+"/slos", docExample)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	got := decode[slo.SLO](t, rec)
	if got.ID.String() != "01900000-0000-7000-8000-000000000001" || got.Revision != 1 {
		t.Errorf("response = %+v", got)
	}
	if loc := rec.Header().Get("Location"); loc != APIPrefix+"/slos/"+got.ID.String() {
		t.Errorf("Location = %q", loc)
	}
	in := svc.gotInput
	if in.Name != "API availability" || in.Indicator.Source.Table != "logs.http_requests" ||
		in.Indicator.Good != "status < 500" || in.Objective.Target != 0.999 ||
		in.TimeWindow.Type != slo.TimeWindowRolling || in.TimeWindow.Duration != "30d" ||
		in.BudgetingMethod != slo.BudgetingOccurrences {
		t.Errorf("decoded input = %+v", in)
	}

	// JSON field names follow the doc's model.
	var raw map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &raw)
	for _, k := range []string{"id", "revision", "name", "description", "indicator", "objective", "timeWindow", "budgetingMethod", "createdAt", "updatedAt"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("response missing %q: %s", k, rec.Body)
		}
	}
	if _, ok := raw["objective"].(map[string]any)["timeslice"]; ok {
		t.Error("occurrences SLO should omit objective.timeslice")
	}
}

func TestCreateSLOValidationError(t *testing.T) {
	svc := newFakeSLOService()
	svc.validation = &slo.ValidationError{Fields: []slo.FieldError{
		{Field: "indicator.good", Code: "forbidden", Message: "subqueries are not allowed"},
		{Field: "budgetingMethod", Code: slo.CodeNotSupportedYet, Message: "timeslices budgeting is not supported yet"},
	}}
	rec := request(t, newSLORouter(svc), http.MethodPost, APIPrefix+"/slos", docExample)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422", rec.Code)
	}
	var body struct {
		Error struct {
			Code    string           `json:"code"`
			Message string           `json:"message"`
			Details []slo.FieldError `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Code != CodeValidation || len(body.Error.Details) != 2 ||
		body.Error.Details[0].Field != "indicator.good" || body.Error.Details[1].Code != slo.CodeNotSupportedYet {
		t.Errorf("body = %s", rec.Body)
	}
}

func TestMalformedJSON(t *testing.T) {
	h := newSLORouter(newFakeSLOService())
	id := "01900000-0000-7000-8000-000000000001"
	for name, tc := range map[string]struct{ method, path, body string }{
		"create syntax":     {http.MethodPost, APIPrefix + "/slos", `{"name": `},
		"create empty":      {http.MethodPost, APIPrefix + "/slos", ``},
		"create wrong type": {http.MethodPost, APIPrefix + "/slos", `{"objective": {"target": "high"}}`},
		"create array":      {http.MethodPost, APIPrefix + "/slos", `[]`},
		"create trailing":   {http.MethodPost, APIPrefix + "/slos", `{} {}`},
		"update syntax":     {http.MethodPut, APIPrefix + "/slos/" + id, `nope`},
		"validate syntax":   {http.MethodPost, APIPrefix + "/slos/validate", `{"good": }`},
	} {
		t.Run(name, func(t *testing.T) {
			rec := request(t, h, tc.method, tc.path, tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (%s)", rec.Code, rec.Body)
			}
			assertErrorCode(t, rec, CodeBadRequest)
		})
	}
}

func TestBodyTooLarge(t *testing.T) {
	big := `{"name": "` + strings.Repeat("x", maxBodyBytes) + `"}`
	rec := request(t, newSLORouter(newFakeSLOService()), http.MethodPost, APIPrefix+"/slos", big)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestGetListUpdateDelete(t *testing.T) {
	svc := newFakeSLOService()
	h := newSLORouter(svc)
	created := decode[slo.SLO](t, request(t, h, http.MethodPost, APIPrefix+"/slos", docExample))
	path := APIPrefix + "/slos/" + created.ID.String()

	rec := request(t, h, http.MethodGet, path, "")
	if rec.Code != http.StatusOK || decode[slo.SLO](t, rec).ID != created.ID {
		t.Fatalf("GET: %d %s", rec.Code, rec.Body)
	}

	rec = request(t, h, http.MethodGet, APIPrefix+"/slos", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list: %d", rec.Code)
	}
	if list := decode[sloList](t, rec); len(list.Items) != 1 {
		t.Errorf("list = %+v", list)
	}

	// Clients may send back a fetched SLO, read-only and unknown fields included.
	fetched := request(t, h, http.MethodGet, path, "").Body.String()
	edited := strings.Replace(fetched, `"target":0.999`, `"target":0.99`, 1)
	edited = strings.Replace(edited, `{"id"`, `{"status":{"rollup":{}},"id"`, 1)
	rec = request(t, h, http.MethodPut, path, edited)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body)
	}
	if got := decode[slo.SLO](t, rec); got.Objective.Target != 0.99 {
		t.Errorf("PUT response = %+v", got)
	}

	if rec = request(t, h, http.MethodDelete, path, ""); rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("DELETE: %d %q", rec.Code, rec.Body)
	}
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		rec = request(t, h, method, path, "")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s after delete: %d", method, rec.Code)
		}
		assertErrorCode(t, rec, CodeNotFound)
	}
	rec = request(t, h, http.MethodPut, path, docExample)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("PUT after delete: %d", rec.Code)
	}
}

func TestListEmptyIsArray(t *testing.T) {
	rec := request(t, newSLORouter(newFakeSLOService()), http.MethodGet, APIPrefix+"/slos", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"items":[]}` {
		t.Errorf("list = %d %s", rec.Code, rec.Body)
	}
}

func TestMalformedIDIsNotFound(t *testing.T) {
	h := newSLORouter(newFakeSLOService())
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		rec := request(t, h, method, APIPrefix+"/slos/not-a-uuid", docExample)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", method, rec.Code)
		}
	}
}

func TestInternalErrorIsNotLeaked(t *testing.T) {
	svc := newFakeSLOService()
	svc.err = errors.New("dial tcp 10.0.0.1:9000: secret detail")
	rec := request(t, newSLORouter(svc), http.MethodGet, APIPrefix+"/slos", "")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	assertErrorCode(t, rec, CodeInternal)
	if strings.Contains(rec.Body.String(), "secret") {
		t.Errorf("internal error leaked: %s", rec.Body)
	}
}

func TestValidateIndicatorHandler(t *testing.T) {
	svc := newFakeSLOService()
	sli := 0.999
	svc.preview = slo.PreviewResult{Good: 999, Total: 1000, SLI: &sli}
	body := `{"source": {"table": "logs.http_requests", "timestampField": "timestamp"},
		"filter": "service = 'api'", "good": "status < 500", "total": "1"}`
	rec := request(t, newSLORouter(svc), http.MethodPost, APIPrefix+"/slos/validate", body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s", rec.Code, rec.Body)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"good":999,"total":1000,"sli":0.999}` {
		t.Errorf("body = %s", got)
	}
	if svc.gotInd.Good != "status < 500" || svc.gotInd.Source.TimestampField != "timestamp" {
		t.Errorf("decoded indicator = %+v", svc.gotInd)
	}

	svc.preview = slo.PreviewResult{}
	rec = request(t, newSLORouter(svc), http.MethodPost, APIPrefix+"/slos/validate", body)
	if got := strings.TrimSpace(rec.Body.String()); got != `{"good":0,"total":0,"sli":null}` {
		t.Errorf("no-data body = %s", got)
	}

	svc.validation = &slo.ValidationError{Fields: []slo.FieldError{{Field: "indicator.good", Code: "syntax_error", Message: "x"}}}
	rec = request(t, newSLORouter(svc), http.MethodPost, APIPrefix+"/slos/validate", body)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid indicator: status = %d", rec.Code)
	}
	assertErrorCode(t, rec, CodeValidation)
}

func TestSLORoutesAbsentWithoutService(t *testing.T) {
	rec := request(t, newTestRouter(nil), http.MethodGet, APIPrefix+"/slos", "")
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404 when no SLO service is configured", rec.Code)
	}
}
