package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"slo-clickhouse/internal/query"
	"slo-clickhouse/internal/slo"
)

// fakeQueryService records the parsed parameters and returns canned results.
type fakeQueryService struct {
	err error

	calls   []string
	gotID   uuid.UUID
	gotAsOf time.Time
	gotReq  query.TimeseriesRequest
	summary query.Summary
	ts      query.Timeseries
}

func (f *fakeQueryService) Summary(_ context.Context, id uuid.UUID, asOf time.Time) (query.Summary, error) {
	f.calls = append(f.calls, "summary")
	f.gotID, f.gotAsOf = id, asOf
	return f.summary, f.err
}

func (f *fakeQueryService) SummaryAll(_ context.Context, asOf time.Time) (query.SummaryList, error) {
	f.calls = append(f.calls, "summaryAll")
	f.gotAsOf = asOf
	if f.err != nil {
		return query.SummaryList{}, f.err
	}
	return query.SummaryList{AsOf: asOf, Items: nil}, nil
}

func (f *fakeQueryService) Timeseries(_ context.Context, id uuid.UUID, req query.TimeseriesRequest) (query.Timeseries, error) {
	f.calls = append(f.calls, "timeseries")
	f.gotID, f.gotReq = id, req
	return f.ts, f.err
}

const viewID = "01900000-0000-7000-8000-000000000001"

func newViewRouter(q QueryService, s SLOService) http.Handler {
	return NewRouter(Deps{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		SLOs:   s,
		Views:  q,
	})
}

func doGet(t *testing.T, h http.Handler, path string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("GET %s: body is not JSON: %q", path, rec.Body.String())
	}
	return rec, body
}

// errField returns error.code and the first detail's field.
func errField(body map[string]any) (code, field string) {
	e, _ := body["error"].(map[string]any)
	code, _ = e["code"].(string)
	if d, ok := e["details"].([]any); ok && len(d) > 0 {
		field, _ = d[0].(map[string]any)["field"].(string)
	}
	return code, field
}

func TestViewsRouting(t *testing.T) {
	q := &fakeQueryService{}
	slos := newFakeSLOService()
	id := uuid.MustParse(viewID)
	slos.items[id] = slo.SLO{ID: id, Name: "x"}
	h := newViewRouter(q, slos)

	rec, body := doGet(t, h, "/api/v1/slos/summary")
	if rec.Code != http.StatusOK || len(q.calls) != 1 || q.calls[0] != "summaryAll" {
		t.Fatalf("GET /slos/summary: %d %v calls=%v", rec.Code, body, q.calls)
	}
	if items, ok := body["items"].([]any); !ok || len(items) != 0 {
		t.Errorf("items = %v, want []", body["items"])
	}
	if !q.gotAsOf.IsZero() {
		t.Errorf("asOf = %s, want zero (now)", q.gotAsOf)
	}

	// /slos/{id} still serves the definition.
	rec, body = doGet(t, h, "/api/v1/slos/"+viewID)
	if rec.Code != http.StatusOK || body["name"] != "x" {
		t.Errorf("GET /slos/{id}: %d %v", rec.Code, body)
	}

	rec, _ = doGet(t, h, "/api/v1/slos/"+viewID+"/summary")
	if rec.Code != http.StatusOK || q.gotID != id || q.calls[len(q.calls)-1] != "summary" {
		t.Errorf("GET /slos/{id}/summary: %d calls=%v", rec.Code, q.calls)
	}
	rec, _ = doGet(t, h, "/api/v1/slos/"+viewID+"/timeseries")
	if rec.Code != http.StatusOK || q.calls[len(q.calls)-1] != "timeseries" {
		t.Errorf("GET /slos/{id}/timeseries: %d calls=%v", rec.Code, q.calls)
	}
}

func TestViewsParams(t *testing.T) {
	tests := []struct {
		name      string
		path      string
		wantCode  int
		wantErr   string // error.code
		wantField string
		check     func(t *testing.T, q *fakeQueryService)
	}{
		{
			name: "list asOf RFC 3339", path: "/api/v1/slos/summary?asOf=2026-12-04T17:17:00Z", wantCode: 200,
			check: func(t *testing.T, q *fakeQueryService) {
				if want := time.Date(2026, 12, 4, 17, 17, 0, 0, time.UTC); !q.gotAsOf.Equal(want) {
					t.Errorf("asOf = %s, want %s", q.gotAsOf, want)
				}
			},
		},
		{
			name: "asOf with offset and fraction is UTC", path: "/api/v1/slos/" + viewID + "/summary?asOf=2026-12-04T18:17:00.5%2B01:00", wantCode: 200,
			check: func(t *testing.T, q *fakeQueryService) {
				want := time.Date(2026, 12, 4, 17, 17, 0, 5e8, time.UTC)
				if !q.gotAsOf.Equal(want) || q.gotAsOf.Location() != time.UTC {
					t.Errorf("asOf = %s, want %s", q.gotAsOf, want)
				}
			},
		},
		{name: "list asOf malformed", path: "/api/v1/slos/summary?asOf=yesterday", wantCode: 400, wantErr: CodeBadRequest, wantField: "asOf"},
		{name: "summary asOf date only", path: "/api/v1/slos/" + viewID + "/summary?asOf=2026-12-04", wantCode: 400, wantErr: CodeBadRequest, wantField: "asOf"},
		{name: "summary malformed id", path: "/api/v1/slos/nope/summary", wantCode: 404, wantErr: CodeNotFound},
		{name: "timeseries malformed id", path: "/api/v1/slos/nope/timeseries", wantCode: 404, wantErr: CodeNotFound},
		{
			name: "timeseries range and step", path: "/api/v1/slos/" + viewID + "/timeseries?from=2026-12-10T00:00:00Z&to=2026-12-11T00:00:00Z&step=15m", wantCode: 200,
			check: func(t *testing.T, q *fakeQueryService) {
				want := query.TimeseriesRequest{
					From: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
					To:   time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC),
					Step: 15 * time.Minute,
				}
				if q.gotReq != want {
					t.Errorf("request = %+v, want %+v", q.gotReq, want)
				}
			},
		},
		{
			name: "timeseries defaults", path: "/api/v1/slos/" + viewID + "/timeseries", wantCode: 200,
			check: func(t *testing.T, q *fakeQueryService) {
				if q.gotReq != (query.TimeseriesRequest{}) {
					t.Errorf("request = %+v, want zero", q.gotReq)
				}
			},
		},
		{name: "timeseries from equals to", path: "/api/v1/slos/" + viewID + "/timeseries?from=2026-12-10T00:00:00Z&to=2026-12-10T00:00:00Z", wantCode: 400, wantErr: CodeBadRequest, wantField: "from"},
		{name: "timeseries from after to", path: "/api/v1/slos/" + viewID + "/timeseries?from=2026-12-11T00:00:00Z&to=2026-12-10T00:00:00Z", wantCode: 400, wantErr: CodeBadRequest, wantField: "from"},
		{name: "timeseries malformed to", path: "/api/v1/slos/" + viewID + "/timeseries?to=12", wantCode: 400, wantErr: CodeBadRequest, wantField: "to"},
		{name: "timeseries invalid step", path: "/api/v1/slos/" + viewID + "/timeseries?step=7m", wantCode: 400, wantErr: CodeBadRequest, wantField: "step"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := &fakeQueryService{}
			rec, body := doGet(t, newViewRouter(q, nil), tt.path)
			if rec.Code != tt.wantCode {
				t.Fatalf("status = %d, want %d: %v", rec.Code, tt.wantCode, body)
			}
			if tt.wantErr != "" {
				code, field := errField(body)
				if code != tt.wantErr || field != tt.wantField {
					t.Errorf("error = %s/%s, want %s/%s: %v", code, field, tt.wantErr, tt.wantField, body)
				}
				if tt.wantCode == 400 && len(q.calls) != 0 {
					t.Errorf("service called on bad params: %v", q.calls)
				}
			}
			if tt.check != nil {
				tt.check(t, q)
			}
		})
	}
}

func TestViewsServiceErrors(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		wantCode  int
		wantErr   string
		wantField string
	}{
		{"not found", slo.ErrNotFound, 404, CodeNotFound, ""},
		{"not supported", fmt.Errorf("views of timeslices budgeting: %w", query.ErrNotSupportedYet), 422, CodeNotSupportedYet, ""},
		{"param error", &query.ParamError{Field: "step", Code: query.CodeInvalidValue, Message: "too many points"}, 400, CodeBadRequest, "step"},
		{"internal", errors.New("clickhouse down"), 500, CodeInternal, ""},
	}
	paths := []string{
		"/api/v1/slos/summary",
		"/api/v1/slos/" + viewID + "/summary",
		"/api/v1/slos/" + viewID + "/timeseries",
	}
	for _, tt := range tests {
		for _, p := range paths {
			t.Run(tt.name+" "+p, func(t *testing.T) {
				rec, body := doGet(t, newViewRouter(&fakeQueryService{err: tt.err}, nil), p)
				code, field := errField(body)
				if rec.Code != tt.wantCode || code != tt.wantErr || field != tt.wantField {
					t.Errorf("got %d %s/%s, want %d %s/%s: %v", rec.Code, code, field, tt.wantCode, tt.wantErr, tt.wantField, body)
				}
				if tt.wantCode == 500 && strings.Contains(rec.Body.String(), "clickhouse down") {
					t.Error("internal error leaked")
				}
			})
		}
	}
}

func TestViewsJSONNulls(t *testing.T) {
	sli := 0.9993
	until := time.Date(2026, 12, 11, 17, 16, 0, 0, time.UTC)
	q := &fakeQueryService{
		summary: query.Summary{
			SLOID: uuid.MustParse(viewID), Revision: 1, AsOf: until, DataUntil: &until,
			Total: 10, Good: 10, SLI: &sli,
			BurnRates: map[string]*float64{"5m": nil, "1h": &sli},
			Status:    slo.StatusHealthy,
		},
		ts: query.Timeseries{Step: "1h", Points: []query.Point{{T: until, RollingSLI: &sli}}},
	}
	h := newViewRouter(q, nil)
	_, body := doGet(t, h, "/api/v1/slos/"+viewID+"/summary")
	for _, k := range []string{"budgetRemaining"} {
		if v, ok := body[k]; !ok || v != nil {
			t.Errorf("%s = %v (present %v), want null", k, v, ok)
		}
	}
	burns, _ := body["burnRates"].(map[string]any)
	if v, ok := burns["5m"]; !ok || v != nil {
		t.Errorf("burnRates.5m = %v, want null", v)
	}
	if body["sli"] != sli || body["status"] != "HEALTHY" || body["dataUntil"] != "2026-12-11T17:16:00Z" {
		t.Errorf("summary body = %v", body)
	}

	_, body = doGet(t, h, "/api/v1/slos/"+viewID+"/timeseries")
	pts, _ := body["points"].([]any)
	if len(pts) != 1 {
		t.Fatalf("points = %v", body["points"])
	}
	p := pts[0].(map[string]any)
	if v, ok := p["bucketSli"]; !ok || v != nil || p["rollingSli"] != sli {
		t.Errorf("point = %v", p)
	}
	if v, ok := body["dataUntil"]; !ok || v != nil {
		t.Errorf("timeseries dataUntil = %v, want null", v)
	}
}
