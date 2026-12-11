-- DEV ONLY: synthetic source table written by tools/datagen.
-- Real deployments point SLOs at existing source tables instead.
CREATE TABLE IF NOT EXISTS logs.http_requests
(
    timestamp   DateTime64(3),
    service     LowCardinality(String),
    route       LowCardinality(String),
    method      LowCardinality(String),
    status      UInt16,
    duration_ms UInt32
)
ENGINE = MergeTree
PARTITION BY toYYYYMMDD(timestamp)
ORDER BY (service, timestamp)
TTL toDateTime(timestamp) + INTERVAL 40 DAY;
