package slo

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"slo-clickhouse/internal/sqlguard"
)

// fakeStore keeps every written row, like the append-only table.
type fakeStore struct {
	rows    []SLO
	deleted map[uuid.UUID]time.Time
	err     error
}

func (f *fakeStore) Insert(_ context.Context, s SLO) error { f.rows = append(f.rows, s); return f.err }
func (f *fakeStore) Update(_ context.Context, s SLO) error { f.rows = append(f.rows, s); return f.err }

func (f *fakeStore) SoftDelete(_ context.Context, id uuid.UUID, at time.Time) error {
	if f.deleted == nil {
		f.deleted = map[uuid.UUID]time.Time{}
	}
	f.deleted[id] = at
	return f.err
}

func (f *fakeStore) Get(_ context.Context, id uuid.UUID) (SLO, error) {
	if _, ok := f.deleted[id]; ok {
		return SLO{}, ErrNotFound
	}
	for i := len(f.rows) - 1; i >= 0; i-- {
		if f.rows[i].ID == id {
			return f.rows[i], nil
		}
	}
	return SLO{}, ErrNotFound
}

func (f *fakeStore) List(context.Context) ([]SLO, error) { return f.rows, nil }

// fakeGuard rejects configured inputs with sqlguard errors.
type fakeGuard struct {
	sourceErr   error
	fragmentErr map[string]error
	calls       []string
}

func (g *fakeGuard) CheckSource(_ context.Context, table, ts string) error {
	g.calls = append(g.calls, "source:"+table+"/"+ts)
	return g.sourceErr
}

func (g *fakeGuard) ValidateFragment(_ context.Context, _, expr string) error {
	g.calls = append(g.calls, "fragment:"+expr)
	return g.fragmentErr[expr]
}

type fakePreviewer struct {
	good, total uint64
	err         error
	called      bool
}

func (p *fakePreviewer) Preview(context.Context, Indicator) (uint64, uint64, error) {
	p.called = true
	return p.good, p.total, p.err
}

type fixture struct {
	svc     *Service
	store   *fakeStore
	guard   *fakeGuard
	preview *fakePreviewer
	clock   time.Time
}

func newFixture() *fixture {
	f := &fixture{
		store:   &fakeStore{},
		guard:   &fakeGuard{fragmentErr: map[string]error{}},
		preview: &fakePreviewer{good: 9, total: 10},
		clock:   time.Date(2026, 12, 11, 10, 0, 0, 123456789, time.UTC),
	}
	f.svc = NewService(f.store, f.guard, f.preview, WithClock(func() time.Time { return f.clock }))
	return f
}

func fieldErrors(t *testing.T, err error) []FieldError {
	t.Helper()
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("err = %v, want *ValidationError", err)
	}
	return ve.Fields
}

func TestCreate(t *testing.T) {
	f := newFixture()
	in := validSLO()
	in.ID = uuid.MustParse("00000000-0000-0000-0000-000000000001") // ignored
	in.Revision = 7                                                // ignored
	in.Name = "  API availability  "

	got, err := f.svc.Create(context.Background(), in)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got.ID == in.ID || got.ID.Version() != 7 {
		t.Errorf("ID = %s, want a fresh UUIDv7", got.ID)
	}
	want := time.Date(2026, 12, 11, 10, 0, 0, 123000000, time.UTC)
	if got.Revision != 1 || !got.CreatedAt.Equal(want) || !got.UpdatedAt.Equal(want) {
		t.Errorf("Create = rev %d created %v updated %v", got.Revision, got.CreatedAt, got.UpdatedAt)
	}
	if got.Name != "API availability" {
		t.Errorf("Name = %q, want trimmed", got.Name)
	}
	if len(f.store.rows) != 1 || f.store.rows[0] != got {
		t.Errorf("stored rows = %+v", f.store.rows)
	}
	wantCalls := []string{"source:logs.http_requests/timestamp", "fragment:service = 'api'", "fragment:status < 500", "fragment:1"}
	if strings.Join(f.guard.calls, "|") != strings.Join(wantCalls, "|") {
		t.Errorf("guard calls = %v, want %v", f.guard.calls, wantCalls)
	}
}

func TestCreateCollectsStaticAndGuardErrors(t *testing.T) {
	f := newFixture()
	f.guard.fragmentErr["status < 500"] = &sqlguard.Error{Target: sqlguard.TargetFragment, Code: sqlguard.CodeForbidden, Message: "no"}
	in := validSLO()
	in.Objective.Target = 2
	_, err := f.svc.Create(context.Background(), in)
	fields := fieldErrors(t, err)
	if len(fields) != 2 || fields[0].Field != FieldObjectiveTarget ||
		fields[1].Field != FieldGood || fields[1].Code != sqlguard.CodeForbidden {
		t.Errorf("fields = %+v", fields)
	}
	if len(f.store.rows) != 0 {
		t.Error("invalid definition was stored")
	}
}

func TestCreateSourceErrors(t *testing.T) {
	t.Run("bad table skips fragment checks", func(t *testing.T) {
		f := newFixture()
		f.guard.sourceErr = &sqlguard.Error{Target: sqlguard.TargetTable, Code: sqlguard.CodeDatabaseNotAllowed, Message: "no"}
		_, err := f.svc.Create(context.Background(), validSLO())
		fields := fieldErrors(t, err)
		if len(fields) != 1 || fields[0].Field != FieldSourceTable || fields[0].Code != sqlguard.CodeDatabaseNotAllowed {
			t.Errorf("fields = %+v", fields)
		}
		if len(f.guard.calls) != 1 {
			t.Errorf("guard calls = %v, want only the source check", f.guard.calls)
		}
	})
	t.Run("bad timestamp still checks fragments", func(t *testing.T) {
		f := newFixture()
		f.guard.sourceErr = &sqlguard.Error{Target: sqlguard.TargetTimestamp, Code: sqlguard.CodeInvalidType, Message: "no"}
		f.guard.fragmentErr["1"] = &sqlguard.Error{Target: sqlguard.TargetFragment, Code: sqlguard.CodeInvalidExpression, Message: "no"}
		_, err := f.svc.Create(context.Background(), validSLO())
		fields := fieldErrors(t, err)
		if len(fields) != 2 || fields[0].Field != FieldTimestampField || fields[1].Field != FieldTotal {
			t.Errorf("fields = %+v", fields)
		}
	})
	t.Run("missing table skips guard", func(t *testing.T) {
		f := newFixture()
		in := validSLO()
		in.Indicator.Source.Table = ""
		_, err := f.svc.Create(context.Background(), in)
		if fields := fieldErrors(t, err); len(fields) != 1 || fields[0].Field != FieldSourceTable {
			t.Errorf("fields = %+v", fields)
		}
		if len(f.guard.calls) != 0 {
			t.Errorf("guard calls = %v, want none", f.guard.calls)
		}
	})
	t.Run("infrastructure error is not a validation error", func(t *testing.T) {
		f := newFixture()
		f.guard.sourceErr = errors.New("dial tcp: connection refused")
		_, err := f.svc.Create(context.Background(), validSLO())
		var ve *ValidationError
		if err == nil || errors.As(err, &ve) {
			t.Errorf("err = %v, want a plain error", err)
		}
	})
}

func TestCreateRejectsUnsupportedVariants(t *testing.T) {
	f := newFixture()
	in := validSLO()
	in.TimeWindow = TimeWindow{Type: TimeWindowCalendarAligned, Duration: "1M"}
	_, err := f.svc.Create(context.Background(), in)
	fields := fieldErrors(t, err)
	if len(fields) != 1 || fields[0].Code != CodeNotSupportedYet {
		t.Errorf("fields = %+v", fields)
	}
}

func TestUpdateRevisionBumpsOnlyOnIndicatorChange(t *testing.T) {
	f := newFixture()
	ctx := context.Background()
	created, err := f.svc.Create(ctx, validSLO())
	if err != nil {
		t.Fatal(err)
	}

	// Objective, window, name and description edits keep the revision.
	edit := created
	edit.Objective.Target = 0.99
	edit.TimeWindow.Duration = "7d"
	edit.Name = "API availability (edited)"
	edit.Description = "desc"
	edit.Indicator.Good = "  status < 500  " // whitespace only
	got, err := f.svc.Update(ctx, created.ID, edit)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != 1 {
		t.Errorf("revision after non-indicator edit = %d, want 1", got.Revision)
	}
	if got.ID != created.ID || !got.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("Update changed identity: %+v", got)
	}
	// Same clock: the update timestamp must still move forward.
	if !got.UpdatedAt.After(created.UpdatedAt) {
		t.Errorf("UpdatedAt %v not after %v", got.UpdatedAt, created.UpdatedAt)
	}

	for i, mutate := range []func(*SLO){
		func(s *SLO) { s.Indicator.Good = "status < 400" },
		func(s *SLO) { s.Indicator.Filter = "" },
		func(s *SLO) { s.Indicator.Total = "method = 'GET'" },
		func(s *SLO) { s.Indicator.Source.TimestampField = "ts" },
	} {
		edit := got
		mutate(&edit)
		f.clock = f.clock.Add(time.Second)
		got, err = f.svc.Update(ctx, created.ID, edit)
		if err != nil {
			t.Fatal(err)
		}
		if want := uint32(i + 2); got.Revision != want {
			t.Errorf("revision after indicator edit %d = %d, want %d", i, got.Revision, want)
		}
	}
}

func TestUpdateIgnoresClientRevision(t *testing.T) {
	f := newFixture()
	created, _ := f.svc.Create(context.Background(), validSLO())
	edit := created
	edit.Revision = 42
	edit.ID = uuid.New()
	got, err := f.svc.Update(context.Background(), created.ID, edit)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != 1 || got.ID != created.ID {
		t.Errorf("Update = rev %d id %s", got.Revision, got.ID)
	}
}

func TestUpdateNotFound(t *testing.T) {
	f := newFixture()
	_, err := f.svc.Update(context.Background(), uuid.New(), validSLO())
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestUpdateValidates(t *testing.T) {
	f := newFixture()
	created, _ := f.svc.Create(context.Background(), validSLO())
	edit := created
	edit.Name = ""
	_, err := f.svc.Update(context.Background(), created.ID, edit)
	if fields := fieldErrors(t, err); len(fields) != 1 || fields[0].Field != FieldName {
		t.Errorf("fields = %+v", fields)
	}
}

func TestDelete(t *testing.T) {
	f := newFixture()
	ctx := context.Background()
	created, _ := f.svc.Create(ctx, validSLO())
	if err := f.svc.Delete(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if at := f.store.deleted[created.ID]; !at.After(created.UpdatedAt) {
		t.Errorf("delete version %v not after %v", at, created.UpdatedAt)
	}
	if _, err := f.svc.Get(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get after delete: %v, want ErrNotFound", err)
	}
	if err := f.svc.Delete(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second Delete: %v, want ErrNotFound", err)
	}
}

func TestValidateIndicator(t *testing.T) {
	t.Run("preview", func(t *testing.T) {
		f := newFixture()
		res, err := f.svc.ValidateIndicator(context.Background(), validSLO().Indicator)
		if err != nil {
			t.Fatal(err)
		}
		if res.Good != 9 || res.Total != 10 || res.SLI == nil || *res.SLI != 0.9 {
			t.Errorf("result = %+v", res)
		}
	})
	t.Run("no events", func(t *testing.T) {
		f := newFixture()
		f.preview.good, f.preview.total = 0, 0
		res, err := f.svc.ValidateIndicator(context.Background(), validSLO().Indicator)
		if err != nil || res.SLI != nil {
			t.Errorf("result = %+v, %v; want nil SLI", res, err)
		}
	})
	t.Run("guard rejection skips preview", func(t *testing.T) {
		f := newFixture()
		f.guard.fragmentErr["status < 500"] = &sqlguard.Error{Target: sqlguard.TargetFragment, Code: sqlguard.CodeSyntax, Message: "bad"}
		_, err := f.svc.ValidateIndicator(context.Background(), validSLO().Indicator)
		if fields := fieldErrors(t, err); len(fields) != 1 || fields[0].Field != FieldGood {
			t.Errorf("fields = %+v", fields)
		}
		if f.preview.called {
			t.Error("preview ran despite guard errors")
		}
	})
	t.Run("static errors", func(t *testing.T) {
		f := newFixture()
		_, err := f.svc.ValidateIndicator(context.Background(), Indicator{})
		if fields := fieldErrors(t, err); len(fields) != 4 {
			t.Errorf("fields = %+v, want 4", fields)
		}
	})
}

func TestPreviewQuery(t *testing.T) {
	q, err := BuildPreviewQuery(validSLO().Indicator)
	if err != nil {
		t.Fatal(err)
	}
	want := "SELECT countIf(status < 500), count() FROM `logs`.`http_requests` " +
		"WHERE `timestamp` >= now() - INTERVAL 1 HOUR AND `timestamp` < now() AND (service = 'api') AND (1)"
	if q != want {
		t.Errorf("query =\n%s\nwant\n%s", q, want)
	}
	ind := validSLO().Indicator
	ind.Filter = ""
	if q, _ := BuildPreviewQuery(ind); !strings.Contains(q, "AND (1) AND (1)") {
		t.Errorf("empty filter query = %s", q)
	}
	ind.Source.Table = "logs.x`; DROP"
	if _, err := BuildPreviewQuery(ind); err == nil {
		t.Error("BuildPreviewQuery accepted a bad identifier")
	}
}
