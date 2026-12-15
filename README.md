# burnrate

Self-hosted SLO manager where **ClickHouse is the only datastore**. Define an SLO from SQL fragments over a table you already have, then see its SLI, error budget, status and burn rates, now or as of any past timestamp.

ClickHouse does the math (1-minute rollups, rolling windows, burn-down series). A thin Go service owns definitions and scheduling, and a React app shows the result.

- **SQL-native indicators**: `good` / `total` / `filter` are SQL expressions over any allowlisted source table.
- **Rollups, not rescans**: a worker aggregates source data into per-minute rollups; reads never touch raw logs.
- **Time travel**: summaries and time series accept `asOf`.
- **Budgeting variants**: occurrences, with timeslices modelled in the schema.
- **Cheap edits**: changing the objective or window recomputes nothing. Changing the indicator triggers a backfill, then a switch-over.
- **Safe user SQL**: fragments are validated (`EXPLAIN AST`, no subqueries, table functions or `;`) and run as a readonly ClickHouse user.

![SLO detail page: error budget burn-down, SLI history and burn rates](docs/screenshots/slo-detail.png)

## Quickstart demo

Requires Docker with Compose v2 and `make`.

```sh
git clone https://github.com/kdelemme/burnrate.git
cd burnrate
make up-all          # ClickHouse + migrations + data generator + api + worker + web
```

`make up-all` seeds 35 days of synthetic HTTP request logs (about 30M rows, roughly 10 s) and keeps streaming new ones.

**1. Create an SLO** from the UI at <http://localhost:3000>, or with the API:

```sh
curl -X POST http://localhost:8080/api/v1/slos \
  -H 'Content-Type: application/json' -d '{
    "name": "Checkout availability",
    "indicator": {
      "source": { "table": "logs.http_requests", "timestampField": "timestamp" },
      "filter": "service = '"'"'checkout'"'"'",
      "good": "status < 500",
      "total": "1"
    },
    "objective": { "target": 0.999 },
    "timeWindow": { "type": "rolling", "duration": "30d" },
    "budgetingMethod": "occurrences"
  }'
```

The worker backfills the window, so the SLO shows data after about a minute.

**2. Look at it**

```sh
curl http://localhost:8080/api/v1/slos/summary                 # all SLOs: SLI, status, budget, burn rates
curl http://localhost:8080/api/v1/slos/<id>/summary            # one SLO
curl http://localhost:8080/api/v1/slos/<id>/timeseries         # burn-down and SLI history
```

**3. Break something.** Inject an incident and watch the budget burn:

```sh
# 50% errors on checkout for 10 minutes
curl -X POST 'http://localhost:8090/incident?service=checkout&kind=errors&rate=0.5&duration=10m'

# 5x latency on search for 15 minutes
curl -X POST 'http://localhost:8090/incident?service=search&kind=latency&rate=5&duration=15m'
```

**4. Clean up**

```sh
make down            # stop, keep data
make nuke            # stop and delete volumes
```

| Service | URL |
| --- | --- |
| Web app | <http://localhost:3000> |
| API | <http://localhost:8080/api/v1> |
| Data generator control | <http://localhost:8090> |
| ClickHouse HTTP / native | `localhost:8123` / `localhost:9000` |

`make up` starts only ClickHouse, migrations and the data generator, which is useful when running the API, worker and web app on the host (`make dev`).

## How it works

```
 source tables (logs.*) ──SELECT as slo_reader──▶ worker ──INSERT as slo_app──▶ slo.rollup_1m
                                                                                    │
 web (React) ──▶ api (Go) ── definitions CRUD ──▶ slo.* ◀── summary / timeseries ───┘
```

- **API** (`apps/api`): REST/JSON for SLO CRUD, indicator validation with last-hour preview, backfill, summaries and time series.
- **Worker** (`apps/worker`): every minute recomputes `[watermark - 5m, now() - 1m)` per SLO; runs backfills in 1-day chunks.
- **Data generator** (`tools/datagen`, dev only): seeds and streams `logs.http_requests` with injectable incidents. See [`tools/datagen/README.md`](tools/datagen/README.md).
- **Migrations** (`tools/migrate`): goose, ClickHouse dialect, SQL embedded in the binary.
- **Web** (`apps/web`): React + Vite + TypeScript. SLO list, detail page with burn-down and SLI charts, range and as-of pickers, create/edit form with live preview.

### API

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` / `POST` | `/api/v1/slos` | List / create |
| `GET` / `PUT` / `DELETE` | `/api/v1/slos/{id}` | Read / update / soft delete |
| `POST` | `/api/v1/slos/validate` | Validate an indicator and preview the last hour |
| `POST` | `/api/v1/slos/{id}/backfill` | Force a recompute |
| `GET` | `/api/v1/slos/summary` | Summary of every SLO (`asOf` supported) |
| `GET` | `/api/v1/slos/{id}/summary` | Summary of one SLO |
| `GET` | `/api/v1/slos/{id}/timeseries` | Burn-down and SLI history |
| `GET` | `/healthz`, `/readyz` | Probes |

## Development

```sh
make help              # list every target
make install           # pnpm install + go mod download
make dev               # ClickHouse + datagen in compose; api, worker, Vite on the host
make test              # unit tests (Go + web)
make test-integration  # integration tests against a throwaway ClickHouse (needs Docker)
make lint              # golangci-lint + ESLint + typecheck
```

Configuration lives in `.env` (copy from `.env.example`; dev defaults are used when absent). The defaults are for local development only.

## Layout

```
apps/api  apps/worker  apps/web   services and UI
tools/migrate  tools/datagen      schema migrations, synthetic data
internal/                         shared Go packages (slo, rollup, query, sqlguard, httpapi, ...)
deploy/clickhouse/                ClickHouse init (users, profiles, dev source table)
```

## Status

Early development. Definitions, rollups, backfill, summary and time-series views, and the web UI work. Budgeting variants beyond occurrences and multi-window burn-rate alerting with webhook, Slack and email channels are next.

## License

[MIT](LICENSE)
