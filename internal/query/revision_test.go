package query

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"slo-clickhouse/internal/slo"
	"slo-clickhouse/internal/store"
)

func TestServingRevision(t *testing.T) {
	id := uuid.MustParse("01900000-0000-7000-8000-000000000001")
	other := uuid.MustParse("01900000-0000-7000-8000-000000000002")
	t1 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 11, 9, 30, 0, 0, time.UTC)
	wm := func(sloID uuid.UUID, rev uint32, until time.Time, complete bool) store.Watermark {
		return store.Watermark{SLOID: sloID, Revision: rev, ProcessedUntil: until, BackfillComplete: complete}
	}
	tests := []struct {
		name    string
		current uint32
		wms     []store.Watermark
		want    Serving
	}{
		{
			name:    "current revision complete",
			current: 1,
			wms:     []store.Watermark{wm(id, 1, t2, true)},
			want:    Serving{Revision: 1, DataUntil: t2},
		},
		{
			name:    "no watermark yet",
			current: 1,
			want:    Serving{Revision: 1, Backfilling: true},
		},
		{
			name:    "first backfill in progress",
			current: 1,
			wms:     []store.Watermark{wm(id, 1, t1, false)},
			want:    Serving{Revision: 1, DataUntil: t1, Backfilling: true},
		},
		{
			name:    "re-backfill after indicator edit serves previous complete revision",
			current: 2,
			wms:     []store.Watermark{wm(id, 1, t1, true), wm(id, 2, t2, false)},
			want:    Serving{Revision: 1, DataUntil: t1},
		},
		{
			name:    "new revision has no watermark yet, previous complete",
			current: 2,
			wms:     []store.Watermark{wm(id, 1, t1, true)},
			want:    Serving{Revision: 1, DataUntil: t1},
		},
		{
			name:    "highest complete revision wins",
			current: 3,
			wms:     []store.Watermark{wm(id, 1, t1, true), wm(id, 2, t2, true), wm(id, 3, t2, false)},
			want:    Serving{Revision: 2, DataUntil: t2},
		},
		{
			name:    "switch-over once the new revision completes",
			current: 2,
			wms:     []store.Watermark{wm(id, 1, t1, true), wm(id, 2, t2, true)},
			want:    Serving{Revision: 2, DataUntil: t2},
		},
		{
			name:    "forced backfill of the only revision",
			current: 1,
			wms:     []store.Watermark{wm(id, 1, t1, false)},
			want:    Serving{Revision: 1, DataUntil: t1, Backfilling: true},
		},
		{
			name:    "older revisions incomplete fall back to current",
			current: 2,
			wms:     []store.Watermark{wm(id, 1, t1, false), wm(id, 2, t2, false)},
			want:    Serving{Revision: 2, DataUntil: t2, Backfilling: true},
		},
		{
			name:    "revisions above current and other SLOs are ignored",
			current: 1,
			wms:     []store.Watermark{wm(id, 2, t2, true), wm(other, 1, t2, true)},
			want:    Serving{Revision: 1, Backfilling: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := map[store.WatermarkKey]store.Watermark{}
			for _, w := range tt.wms {
				m[w.Key()] = w
			}
			got := ServingRevision(slo.SLO{ID: id, Revision: tt.current}, m)
			if got != tt.want {
				t.Errorf("ServingRevision = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestServingEnd(t *testing.T) {
	until := time.Date(2026, 12, 11, 17, 0, 0, 0, time.UTC)
	s := Serving{Revision: 1, DataUntil: until}
	if got := s.End(until.Add(time.Hour)); !got.Equal(until) {
		t.Errorf("End after watermark = %s, want capped %s", got, until)
	}
	past := until.Add(-48 * time.Hour)
	if got := s.End(past); !got.Equal(past) {
		t.Errorf("End before watermark = %s, want %s", got, past)
	}
	if got := (Serving{}).End(past); !got.Equal(past) {
		t.Errorf("End without watermark = %s, want %s", got, past)
	}
}
