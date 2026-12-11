-- +goose NO TRANSACTION
-- ClickHouse has no transactions; each statement applies on its own.

-- +goose Up
-- +goose StatementBegin
-- Definitions: CRUD via ReplacingMergeTree + soft delete.
-- Always read with FINAL and filter is_deleted = 0.
CREATE TABLE IF NOT EXISTS slo.definitions (
  id                    UUID,
  revision              UInt32,          -- bumped when the indicator changes
  name                  String,
  description           String,
  source_table          String,
  timestamp_field       String,
  filter_query          String,          -- '' = none
  good_query            String,
  total_query           String,
  objective             Float64,
  time_window_type      Enum8('rolling' = 1, 'calendarAligned' = 2),
  time_window_duration  String,          -- '7d', '30d', '1w', '1M'
  budgeting_method      Enum8('occurrences' = 1, 'timeslices' = 2),
  timeslice_target      Nullable(Float64),
  timeslice_window_sec  Nullable(UInt32),
  created_at            DateTime64(3),
  updated_at            DateTime64(3),
  is_deleted            UInt8
) ENGINE = ReplacingMergeTree(updated_at, is_deleted)
ORDER BY id
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS slo.definitions
-- +goose StatementEnd
