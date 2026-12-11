# datagen (dev only)

Writes synthetic HTTP request logs into `logs.http_requests` so SLOs have a
source table to read in the local stack. Runs as the `datagen` compose service
(`make up`). It writes as the ClickHouse admin user: `slo_app` has no access to
source databases and `slo_reader` is readonly.

## Behaviour

1. **Seed.** If the table holds less than one hour of data, it inserts
   `DATAGEN_SEED_DAYS` of history at `DATAGEN_RPS`, server-side
   (`INSERT ... SELECT FROM numbers(n)`, one statement per day). The seed
   includes a few historical incidents (error spikes and latency
   regressions on each service) so charts are not flat.
2. **Live stream.** Every second it inserts `DATAGEN_RPS` rows for the
   previous second. After a restart it fills a gap of up to one hour.

Rows are spread over three services (`api`, `checkout`, `search`) with a
baseline 0.05% 5xx rate, 2% 404s and log-normal latency (median 40/100/60 ms).

Default seed (35 days at 10 rows/s, about 30M rows) takes about 10 s on a
laptop.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `DATAGEN_SEED_DAYS` | `35` | Days of history to seed (0 disables) |
| `DATAGEN_RPS` | `10` | Rows per second, seed and live |
| `DATAGEN_INCIDENTS` | empty | Recurring live incidents (below) |
| `DATAGEN_LISTEN_ADDR` | `:8090` | Control endpoint |

Plus the shared `CLICKHOUSE_ADDR`, `CLICKHOUSE_ADMIN_USER`,
`CLICKHOUSE_ADMIN_PASSWORD`, `LOG_LEVEL`.

`DATAGEN_INCIDENTS` is a comma-separated list of
`service:kind:rate:duration@everyInterval`, aligned to the Unix epoch:

```
DATAGEN_INCIDENTS=checkout:errors:0.2:10m@every6h,search:latency:4:5m@every2h
```

- `kind=errors`: `rate` is the 5xx share in (0, 1].
- `kind=latency`: `rate` is a latency multiplier in [1, 100].

Recurring incidents apply to the live stream only, not to the seed.

## Control endpoint

```sh
# 50% errors on checkout for 10 minutes
curl -X POST 'http://localhost:8090/incident?service=checkout&kind=errors&rate=0.5&duration=10m'

# 5x latency on search for 15 minutes
curl -X POST 'http://localhost:8090/incident?service=search&kind=latency&rate=5&duration=15m'

# Active incidents
curl http://localhost:8090/incidents
```
