// Package query computes SLO views from the 1m rollup (slo.rollup_1m):
// summaries (SLI, error budget, burn rates, status) for one or all SLOs and
// chart timeseries, current or as of a past time. ClickHouse does the math;
// this package builds the SQL, picks the serving revision and caps every
// query at the rollup watermark.
//
// Queries run on the app connection (slo_app, SELECT on slo.*) with
// server-side {name:Type} parameters only: no user input is spliced into SQL.
package query

import (
	"time"

	"slo-clickhouse/internal/slo"
	"slo-clickhouse/internal/store"
)

// Serving is the revision a view reads and how far its data goes.
type Serving struct {
	// Revision is the highest revision ≤ the SLO's current revision whose
	// backfill has completed, else the current revision.
	Revision uint32
	// DataUntil is the exclusive end of the revision's rolled-up data
	// (processed_until). Zero when the revision has no watermark yet, i.e. the
	// worker has not started its backfill.
	DataUntil time.Time
	// Backfilling is set when no revision ≤ current has completed its
	// backfill, so the current revision is served while it is still being
	// backfilled (its window may be partly or fully empty).
	Backfilling bool
}

// HasData reports whether the serving revision has a watermark.
func (s Serving) HasData() bool { return !s.DataUntil.IsZero() }

// End caps asOf at the serving revision's data: min(asOf, DataUntil). With no
// watermark it returns asOf.
func (s Serving) End(asOf time.Time) time.Time {
	if s.HasData() && s.DataUntil.Before(asOf) {
		return s.DataUntil
	}
	return asOf
}

// ServingRevision picks the revision to serve for def (plan Open Questions:
// highest revision ≤ current with backfill_complete = 1; else the current one,
// reported as backfilling). After an indicator edit the previous complete
// revision keeps being served until the new one's backfill completes; the
// worker no longer advances old revisions, so their DataUntil stays at the
// time of the edit.
func ServingRevision(def slo.SLO, wms map[store.WatermarkKey]store.Watermark) Serving {
	for rev := def.Revision; rev > 0; rev-- {
		if wm, ok := wms[store.WatermarkKey{SLOID: def.ID, Revision: rev}]; ok && wm.BackfillComplete {
			return Serving{Revision: rev, DataUntil: wm.ProcessedUntil.UTC()}
		}
	}
	s := Serving{Revision: def.Revision, Backfilling: true}
	if wm, ok := wms[store.WatermarkKey{SLOID: def.ID, Revision: def.Revision}]; ok {
		s.DataUntil = wm.ProcessedUntil.UTC()
	}
	return s
}
