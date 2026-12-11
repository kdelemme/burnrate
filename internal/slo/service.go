package slo

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"slo-clickhouse/internal/sqlguard"
)

// DefinitionsStore persists definitions (store.Definitions).
type DefinitionsStore interface {
	Insert(ctx context.Context, s SLO) error
	Update(ctx context.Context, s SLO) error
	SoftDelete(ctx context.Context, id uuid.UUID, at time.Time) error
	// Get returns ErrNotFound for missing or deleted definitions.
	Get(ctx context.Context, id uuid.UUID) (SLO, error)
	List(ctx context.Context) ([]SLO, error)
}

// Guard checks indicator sources and SQL fragments against ClickHouse
// (sqlguard.Guard). User errors are *sqlguard.Error; any other error is an
// infrastructure failure.
type Guard interface {
	CheckSource(ctx context.Context, table, timestampField string) error
	ValidateFragment(ctx context.Context, table, expr string) error
}

// Previewer counts an indicator's good and total events over the last hour
// (ReaderPreviewer). It is only called after the guard accepted the
// indicator.
type Previewer interface {
	Preview(ctx context.Context, ind Indicator) (good, total uint64, err error)
}

// Service owns SLO definitions: validation, IDs, revisions and soft delete.
type Service struct {
	defs    DefinitionsStore
	guard   Guard
	preview Previewer
	now     func() time.Time
	newID   func() (uuid.UUID, error)
}

// ServiceOption customises NewService.
type ServiceOption func(*Service)

// WithClock overrides the time source (tests).
func WithClock(now func() time.Time) ServiceOption {
	return func(s *Service) { s.now = now }
}

// WithIDGenerator overrides UUIDv7 generation (tests).
func WithIDGenerator(newID func() (uuid.UUID, error)) ServiceOption {
	return func(s *Service) { s.newID = newID }
}

// NewService builds the definitions service.
func NewService(defs DefinitionsStore, guard Guard, preview Previewer, opts ...ServiceOption) *Service {
	s := &Service{defs: defs, guard: guard, preview: preview, now: time.Now, newID: uuid.NewV7}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// timestamp returns the current time truncated to the stored precision
// (DateTime64(3)), strictly after `after` so a new row always wins the
// ReplacingMergeTree version comparison.
func (s *Service) timestamp(after time.Time) time.Time {
	t := s.now().UTC().Truncate(time.Millisecond)
	if !t.After(after) {
		t = after.Add(time.Millisecond)
	}
	return t
}

// Create validates a new definition and stores it as revision 1. ID,
// revision and timestamps in the input are ignored.
func (s *Service) Create(ctx context.Context, in SLO) (SLO, error) {
	in = in.Normalize()
	if err := s.validate(ctx, in); err != nil {
		return SLO{}, err
	}
	id, err := s.newID()
	if err != nil {
		return SLO{}, fmt.Errorf("slo: generate id: %w", err)
	}
	now := s.timestamp(time.Time{})
	in.ID, in.Revision, in.CreatedAt, in.UpdatedAt = id, 1, now, now
	if err := s.defs.Insert(ctx, in); err != nil {
		return SLO{}, err
	}
	return in, nil
}

// Update replaces a definition. The revision is bumped only when the
// indicator changes; objective, window and budgeting edits keep it.
func (s *Service) Update(ctx context.Context, id uuid.UUID, in SLO) (SLO, error) {
	old, err := s.defs.Get(ctx, id)
	if err != nil {
		return SLO{}, err
	}
	in = in.Normalize()
	if err := s.validate(ctx, in); err != nil {
		return SLO{}, err
	}
	in.ID, in.CreatedAt, in.Revision = old.ID, old.CreatedAt, old.Revision
	if !old.Indicator.Equal(in.Indicator) {
		in.Revision = old.Revision + 1
	}
	in.UpdatedAt = s.timestamp(old.UpdatedAt)
	if err := s.defs.Update(ctx, in); err != nil {
		return SLO{}, err
	}
	return in, nil
}

// Delete soft-deletes a definition.
func (s *Service) Delete(ctx context.Context, id uuid.UUID) error {
	old, err := s.defs.Get(ctx, id)
	if err != nil {
		return err
	}
	return s.defs.SoftDelete(ctx, id, s.timestamp(old.UpdatedAt))
}

// Get returns a definition or ErrNotFound.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (SLO, error) {
	return s.defs.Get(ctx, id)
}

// List returns all live definitions.
func (s *Service) List(ctx context.Context) ([]SLO, error) {
	return s.defs.List(ctx)
}

// ValidateIndicator runs every indicator check and, when they pass, the
// last-hour preview (POST /slos/validate).
func (s *Service) ValidateIndicator(ctx context.Context, ind Indicator) (PreviewResult, error) {
	ind = ind.Normalize()
	errs := ValidateIndicator(ind)
	errs, err := s.guardIndicator(ctx, ind, errs)
	if err != nil {
		return PreviewResult{}, err
	}
	if len(errs) > 0 {
		return PreviewResult{}, &ValidationError{Fields: errs}
	}
	good, total, err := s.preview.Preview(ctx, ind)
	if err != nil {
		return PreviewResult{}, err
	}
	return NewPreviewResult(good, total), nil
}

// validate runs static validation plus the ClickHouse-backed guard checks
// and returns a *ValidationError holding every failure.
func (s *Service) validate(ctx context.Context, in SLO) error {
	errs, err := s.guardIndicator(ctx, in.Indicator, Validate(in))
	if err != nil {
		return err
	}
	if len(errs) > 0 {
		return &ValidationError{Fields: errs}
	}
	return nil
}

// guardIndicator appends the guard's findings to errs. Checks whose inputs
// already failed static validation are skipped; fragments are checked only
// against a valid source. A non-nil error is an infrastructure failure.
func (s *Service) guardIndicator(ctx context.Context, ind Indicator, errs []FieldError) ([]FieldError, error) {
	if hasFieldError(errs, "indicator.source") {
		return errs, nil
	}
	if err := s.guard.CheckSource(ctx, ind.Source.Table, ind.Source.TimestampField); err != nil {
		fe, ok := guardFieldError(err, "")
		if !ok {
			return nil, fmt.Errorf("slo: check source: %w", err)
		}
		errs = append(errs, fe)
		if fe.Field == FieldSourceTable {
			return errs, nil // fragments cannot be checked without a table
		}
	}
	for _, f := range []struct{ field, expr string }{
		{FieldFilter, ind.Filter}, {FieldGood, ind.Good}, {FieldTotal, ind.Total},
	} {
		if f.expr == "" || hasFieldError(errs, f.field) {
			continue
		}
		if err := s.guard.ValidateFragment(ctx, ind.Source.Table, f.expr); err != nil {
			fe, ok := guardFieldError(err, f.field)
			if !ok {
				return nil, fmt.Errorf("slo: validate %s: %w", f.field, err)
			}
			errs = append(errs, fe)
		}
	}
	return errs, nil
}

// guardFieldError maps a sqlguard user error to a field error. fragmentField
// is the field a fragment error belongs to.
func guardFieldError(err error, fragmentField string) (FieldError, bool) {
	ge, ok := sqlguard.AsError(err)
	if !ok {
		return FieldError{}, false
	}
	field := fragmentField
	switch ge.Target {
	case sqlguard.TargetTable:
		field = FieldSourceTable
	case sqlguard.TargetTimestamp:
		field = FieldTimestampField
	case sqlguard.TargetFragment:
		if field == "" {
			field = FieldIndicator
		}
	}
	return FieldError{Field: field, Code: ge.Code, Message: ge.Message}, true
}
