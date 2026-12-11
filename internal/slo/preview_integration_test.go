//go:build integration

package slo_test

import (
	"context"
	"errors"
	"testing"

	"slo-clickhouse/internal/chtest"
	"slo-clickhouse/internal/slo"
	"slo-clickhouse/internal/sqlguard"
	"slo-clickhouse/internal/store"
)

func docIndicator() slo.Indicator {
	return slo.Indicator{
		Source: slo.Source{Table: "logs.http_requests", TimestampField: "timestamp"},
		Filter: "service = 'api'",
		Good:   "status < 500",
		Total:  "1",
	}
}

// TestPreviewAndService runs the indicator preview and the definitions
// service against seeded source rows, with the real guard and store.
func TestPreviewAndService(t *testing.T) {
	ch := chtest.Start(t)
	ctx := context.Background()

	// Last hour: api 7 good + 3 bad, checkout 4 rows. Older rows (2h ago and
	// in the future) must be excluded.
	seed := `INSERT INTO logs.http_requests (timestamp, service, route, method, status, duration_ms)
SELECT now64(3) - INTERVAL (number + 1) MINUTE, 'api', '/v1/users', 'GET', if(number < 7, 200, 503), 10 FROM numbers(10)
UNION ALL
SELECT now64(3) - INTERVAL 5 MINUTE, 'checkout', '/v1/pay', 'POST', 500, 900 FROM numbers(4)
UNION ALL
SELECT now64(3) - INTERVAL 2 HOUR, 'api', '/v1/users', 'GET', 500, 10 FROM numbers(50)
UNION ALL
SELECT now64(3) + INTERVAL 1 HOUR, 'api', '/v1/users', 'GET', 500, 10 FROM numbers(5)`
	if err := ch.Admin.Exec(ctx, seed); err != nil {
		t.Fatalf("seed: %v", err)
	}

	t.Run("Preview", func(t *testing.T) {
		good, total, err := slo.Preview(ctx, ch.Reader, docIndicator())
		if err != nil {
			t.Fatal(err)
		}
		if good != 7 || total != 10 {
			t.Errorf("Preview = %d/%d, want 7/10", good, total)
		}
		ind := docIndicator()
		ind.Filter = ""
		ind.Total = "method = 'GET'"
		good, total, err = slo.Preview(ctx, ch.Reader, ind)
		if err != nil || good != 7 || total != 10 {
			t.Errorf("Preview(no filter, GET) = %d/%d, %v; want 7/10", good, total, err)
		}
	})

	t.Run("Preview runtime error is a validation error", func(t *testing.T) {
		ind := docIndicator()
		ind.Good = "throwIf(status = 503, 'boom') = 0"
		_, _, err := slo.Preview(ctx, ch.Reader, ind)
		var ve *slo.ValidationError
		if !errors.As(err, &ve) || ve.Fields[0].Field != slo.FieldIndicator || ve.Fields[0].Code != slo.CodeQueryFailed {
			t.Errorf("err = %v, want query_failed on indicator", err)
		}
	})

	svc := slo.NewService(store.NewDefinitions(ch.App), sqlguard.New(ch.Reader, []string{"logs"}),
		slo.ReaderPreviewer{Reader: ch.Reader})

	t.Run("ValidateIndicator", func(t *testing.T) {
		res, err := svc.ValidateIndicator(ctx, docIndicator())
		if err != nil {
			t.Fatal(err)
		}
		if res.Good != 7 || res.Total != 10 || res.SLI == nil || *res.SLI != 0.7 {
			t.Errorf("result = %+v", res)
		}
	})

	t.Run("ClickHouse errors map to fields", func(t *testing.T) {
		ind := docIndicator()
		ind.Filter = "no_such_column = 'api'"
		ind.Good = "status < 'abc'"
		ind.Total = "(SELECT 1) = 1"
		_, err := svc.ValidateIndicator(ctx, ind)
		var ve *slo.ValidationError
		if !errors.As(err, &ve) {
			t.Fatalf("err = %v, want *ValidationError", err)
		}
		want := map[string]string{
			slo.FieldFilter: sqlguard.CodeInvalidExpression,
			slo.FieldGood:   sqlguard.CodeInvalidExpression,
			slo.FieldTotal:  sqlguard.CodeForbidden,
		}
		if len(ve.Fields) != len(want) {
			t.Fatalf("fields = %+v", ve.Fields)
		}
		for _, f := range ve.Fields {
			if want[f.Field] != f.Code {
				t.Errorf("field %s: code %s (%s), want %s", f.Field, f.Code, f.Message, want[f.Field])
			}
		}

		ind = docIndicator()
		ind.Source.TimestampField = "status"
		_, err = svc.ValidateIndicator(ctx, ind)
		if !errors.As(err, &ve) || ve.Fields[0].Field != slo.FieldTimestampField {
			t.Errorf("timestamp error = %v", err)
		}
	})

	t.Run("create, update, delete", func(t *testing.T) {
		in := slo.SLO{
			Name:            "API availability",
			Indicator:       docIndicator(),
			Objective:       slo.Objective{Target: 0.999},
			TimeWindow:      slo.TimeWindow{Type: slo.TimeWindowRolling, Duration: "30d"},
			BudgetingMethod: slo.BudgetingOccurrences,
		}
		created, err := svc.Create(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		edit := created
		edit.Objective.Target = 0.99
		updated, err := svc.Update(ctx, created.ID, edit)
		if err != nil || updated.Revision != 1 {
			t.Fatalf("objective edit = rev %d, %v; want 1", updated.Revision, err)
		}
		edit = updated
		edit.Indicator.Good = "status < 400"
		updated, err = svc.Update(ctx, created.ID, edit)
		if err != nil || updated.Revision != 2 {
			t.Fatalf("indicator edit = rev %d, %v; want 2", updated.Revision, err)
		}
		got, err := svc.Get(ctx, created.ID)
		if err != nil || got.Revision != 2 || got.Objective.Target != 0.99 || got.Indicator.Good != "status < 400" {
			t.Fatalf("Get = %+v, %v", got, err)
		}
		if err := svc.Delete(ctx, created.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Get(ctx, created.ID); !errors.Is(err, slo.ErrNotFound) {
			t.Errorf("Get after delete = %v", err)
		}
	})
}
