-- +goose NO TRANSACTION
-- ClickHouse has no transactions; each statement applies on its own.

-- +goose Up
-- +goose StatementBegin
-- 1m rollup; recomputing a minute overwrites it.
CREATE TABLE IF NOT EXISTS slo.rollup_1m (
  slo_id      UUID,
  revision    UInt32,
  ts          DateTime,
  good        UInt64,
  total       UInt64,
  computed_at DateTime64(3)
) ENGINE = ReplacingMergeTree(computed_at)
PARTITION BY toYYYYMM(ts)
ORDER BY (slo_id, revision, ts)
TTL ts + INTERVAL 400 DAY
-- +goose StatementEnd

-- +goose StatementBegin
-- Rollup progress per SLO revision. backfill_complete is a plan addition: the
-- API serves the highest revision whose backfill has completed.
CREATE TABLE IF NOT EXISTS slo.rollup_watermark (
  slo_id            UUID,
  revision          UInt32,
  processed_until   DateTime,
  backfill_complete UInt8 DEFAULT 0,
  updated_at        DateTime64(3)
) ENGINE = ReplacingMergeTree(updated_at)
ORDER BY (slo_id, revision)
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS slo.rollup_watermark
-- +goose StatementEnd

-- +goose StatementBegin
DROP TABLE IF EXISTS slo.rollup_1m
-- +goose StatementEnd
