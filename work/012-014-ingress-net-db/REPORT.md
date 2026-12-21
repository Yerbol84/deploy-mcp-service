# Work 012–014 — Product ingress, inter-product network, bundled PostgreSQL

**Status:** implemented, local commit on `main`; server untouched, not pushed.

## 012 — Product ingress (Caddy)
- Executor-managed `iqd-edge` (`caddy:2.8-alpine`, HTTP published on `127.0.0.1:18080`; internal port 8080, `auto_https off`).
- Caddyfile generated from ledger (`products` + active release domains + `active_slot`/upstream `iqd-<product>-production-<slot>:<port>`); maintenance flag returns 503 with `Retry-After` and `Cache-Control: no-store`; self-contained fallback page.
- Config/pages delivered via Docker archive API (works when executor itself runs in a container, no host bind paths); validate + atomic replace + graceful reload on deploy switch and rollback.
- CLI: `iqd cli edge caddy on|off|status`; `off` persists `caddy_enabled=0` and disables reconciliation.
- Cloudflared container renamed to `iqd-cloudflared`; docs updated.

## 013 — Inter-product network
- `network.depends_on: [{product, port}]` in manifest/schema/validator.
- Ledger `grants` used for `domain` and `network` (`consume`); CLI `iqd cli grant-add --kind domain|network --value …` and `grant-list`; enforced at register and deploy (`GRANT_REQUIRED`, `NEEDS_HUMAN/authorize`).
- Provider gets DNS alias `<product>` on its edge network; consumer (and migrator) connects to provider edge network for granted dependencies.

## 014 — Bundled PostgreSQL / external DB
- `stateful_with_bundled_db` + `db.mode=bundled`, `db.engine=postgres`: container `iqd-<product>-<env>-db`, image `postgres:16-alpine` unless `db.image`, only `intNet(product)`, volume `iqd_<product>_<env>_db:/var/lib/postgresql/data`, `db.resources`, labels `iqd.managed/iqd.product/iqd.role=db`.
- Generated app/migrator passwords stored as `<product>/db_app_password`, `<product>/db_migrator_password`; app gets `db.url_env`, migrator gets `db.migrator_url_env`; readiness wait via TCP `pg_isready`; idempotent app-role init (DML only).
- External DB: `<product>/db_url` pinned secret, injected into `db.url_env`; migrations run when `db.migrate_command` is present (also external).
- Validation no longer requires `runner_image` for `lifecycle=app`; empty lifecycle treated as `runner` in migrator. `get_capabilities` docs updated.

## Tests
`make ci` green (gofmt, vet, `go test ./...`, lint_canon, state_model, check_schemas). Added tests: grants/CLI, manifest depends_on & lifecycle=app, DB URLs/container spec/readiness/init SQL, grant enforcement, docker aliases/Exec/CopyToContainer, Caddyfile generation & ledger loading, Ensure container flow & disabled mode.

## Gaps / notes
- No real-server/Docker e2e run (per instruction); DB role init and Caddy reload verified by unit/mock tests only.
- Maintenance flag file is wired in Caddyfile but no admin toggle tool was requested.
- Caddy upstreams use existing `iqd-<product>-production-<slot>` naming (not literal `prod`).
