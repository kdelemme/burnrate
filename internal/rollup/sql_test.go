package rollup

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"slo-clickhouse/internal/slo"
	"slo-clickhouse/internal/sqlguard"
)

func docSLO() slo.SLO {
	return slo.SLO{
		ID:       uuid.MustParse("01900000-0000-7000-8000-000000000001"),
		Revision: 1,
		Name:     "API availability",
		Indicator: slo.Indicator{
			Source: slo.Source{Table: "logs.http_requests", TimestampField: "timestamp"},
			Filter: "service = 'api'",
			Good:   "status < 500",
			Total:  "1",
		},
		Objective:       slo.Objective{Target: 0.999},
		TimeWindow:      slo.TimeWindow{Type: slo.TimeWindowRolling, Duration: "30d"},
		BudgetingMethod: slo.BudgetingOccurrences,
	}
}

var allowed = []string{"logs"}

func TestBuildSelectGolden(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*slo.SLO)
		want string
	}{
		"doc availability": {
			edit: func(*slo.SLO) {},
			want: "SELECT toStartOfMinute(`timestamp`) AS __slo_ts, countIf(status < 500) AS __slo_good, count() AS __slo_total" +
				" FROM `logs`.`http_requests`" +
				" WHERE `timestamp` >= {from:DateTime('UTC')} AND `timestamp` < {to:DateTime('UTC')}" +
				" AND (service = 'api') AND (1)" +
				" GROUP BY __slo_ts ORDER BY __slo_ts",
		},
		"empty filter is 1": {
			edit: func(s *slo.SLO) {
				s.Indicator.Filter = ""
				s.Indicator.Good = "duration_ms < 300"
				s.Indicator.Total = "status < 500"
				s.Indicator.Source.TimestampField = "ts"
			},
			want: "SELECT toStartOfMinute(`ts`) AS __slo_ts, countIf(duration_ms < 300) AS __slo_good, count() AS __slo_total" +
				" FROM `logs`.`http_requests`" +
				" WHERE `ts` >= {from:DateTime('UTC')} AND `ts` < {to:DateTime('UTC')}" +
				" AND (1) AND (status < 500)" +
				" GROUP BY __slo_ts ORDER BY __slo_ts",
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := docSLO()
			tc.edit(&s)
			got, err := BuildSelect(s, allowed)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("BuildSelect =\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}

func TestBuildSelectRejects(t *testing.T) {
	for name, edit := range map[string]func(*slo.SLO){
		"db not allowlisted":    func(s *slo.SLO) { s.Indicator.Source.Table = "system.users" },
		"no db":                 func(s *slo.SLO) { s.Indicator.Source.Table = "http_requests" },
		"quoted table":          func(s *slo.SLO) { s.Indicator.Source.Table = "logs.`x` UNION ALL" },
		"bad timestamp":         func(s *slo.SLO) { s.Indicator.Source.TimestampField = "timestamp) OR (1" },
		"semicolon":             func(s *slo.SLO) { s.Indicator.Good = "1; DROP TABLE slo.definitions" },
		"breaks out of parens":  func(s *slo.SLO) { s.Indicator.Filter = "1) OR (1" },
		"comment":               func(s *slo.SLO) { s.Indicator.Total = "1 -- x" },
		"empty good":            func(s *slo.SLO) { s.Indicator.Good = "" },
		"empty total":           func(s *slo.SLO) { s.Indicator.Total = "" },
		"unterminated quote":    func(s *slo.SLO) { s.Indicator.Filter = "service = 'api" },
		"closing paren in good": func(s *slo.SLO) { s.Indicator.Good = "status < 500) AS g, 1 AS x FROM t WHERE (1" },
	} {
		t.Run(name, func(t *testing.T) {
			s := docSLO()
			edit(&s)
			if q, err := BuildSelect(s, allowed); err == nil {
				t.Errorf("BuildSelect accepted %+v:\n%s", s.Indicator, q)
			}
		})
	}
}

func TestBuildSelectLexicalErrorsKeepGuardType(t *testing.T) {
	s := docSLO()
	s.Indicator.Good = "1;"
	_, err := BuildSelect(s, allowed)
	if ge, ok := sqlguard.AsError(err); !ok || ge.Code != sqlguard.CodeForbidden {
		t.Errorf("err = %v, want wrapped sqlguard forbidden error", err)
	}
	if !strings.Contains(err.Error(), s.ID.String()) {
		t.Errorf("err = %v, want SLO id in message", err)
	}
}

func TestParamTime(t *testing.T) {
	loc := time.FixedZone("x", 2*3600)
	if got := ParamTime(time.Date(2026, 12, 11, 12, 5, 0, 0, loc)); got != "2026-12-11 10:05:00" {
		t.Errorf("ParamTime = %q", got)
	}
}
