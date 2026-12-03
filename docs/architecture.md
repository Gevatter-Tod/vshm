# vshm Architecture

vshm is a single-binary host monitoring agent that runs under systemd. It consists of:

- **CLI** (`cmd/vshm/main.go`, `internal/cli`): the only entry point. Commands exactly:
  `validate-config` (schema/values/duplicates/ranges/paths/secret permissions, no network/send),
  `validate-matrix` (non-sending compatibility), `check [ID]` (named or all checks once, no incident
  mutation, no send, nothing persisted), `once` (one full monitoring pass on the worker pool —
  observations recorded through the incident/outbox pipeline, one sanitized line per check plus a
  summary, then exit), `status` (observations/ages, incidents, outbox counts+reasons, storage fault),
  `test-matrix` (the only sending command: explicit encrypted test), `run` (foreground agent),
  `help [command]` (usage overview, or command-specific usage via `vshm --help` / `vshm help` /
  `vshm <command> --help`; pure local command — no config, state dir or network needed, exits 0).
  `run` wires the scheduler (WP-03), the daily report scheduler (WP-11) and the outbox delivery loop
  (WP-12) on the fail-closed Matrix transport: Matrix validation is never a startup prerequisite —
  delivery fails closed while monitoring and persistence continue. Startup behavior: every check
  runs promptly; each recorded observation triggers an immediate outbox flush (failure/recovery
  messages go out as soon as they are recorded, not at the next 30 s tick); once the startup pass
  completes, the current-date report is enqueued and sent immediately (the per-date dedupe key
  prevents duplicates), then reports follow the configured schedule. The outbox loop also processes
  one batch immediately at start, so events left pending before a restart are retried promptly.
  Errors exit nonzero, sanitized; unknown commands and unknown flags print the usage overview to
  stderr and exit nonzero.
  See `docs/operations.md`. Startup delivery mechanics: `outbox.Manager.Flush` processes one
  pending batch on demand (coalescing with the loop, which also processes one batch immediately at
  start so pre-restart pending events are retried promptly); `reports.ReportNow` is idempotent per
  local date via the dedupe key; the CLI pass observer fires an async flush after every recorded
  observation and signals the agent once every configured check has produced its startup observation.
- **Config** (`internal/config`): TOML configuration with validation and secrets handling.
- **Storage** (`internal/storage`): SQLite-backed persistence with process locking, schema management, and time-based pruning.
- **Scheduler** (`internal/scheduler`): Monotonic cadence with four concurrent workers, non-overlapping checks, and deadline enforcement. Adapters own cleanup of their connections/process groups on context cancellation; if cleanup exceeds the 2 s grace the scheduler reports `ErrCleanupTimeout` and the agent exits nonzero. Cleanup ownership: the adapter releases its connections and kills its subprocess process group when the context is done, before `Run` returns ("Run returned" means "cleanup finished"); adapters implementing `io.Closer` are closed once after the workers stop.
- **Check Adapters** (`internal/checks`): Read-only check implementations (systemd, HTTP, ping, MySQL, WebDAV).
- **Incidents** (`internal/incidents`): Incident state transitions with one Matrix notification per incident: the first failed observation opens the incident and enqueues exactly one failure event; repeat failures while it is open are recorded (observation + last-failure update) but enqueue no further event and keep the original `since`; the first later success closes it and enqueues one recovery event; a success without an open incident is silent. Observation + incident transition + event(s) are written in one store transaction. Failure events carry unique IDs `evt-failure-<check>-<unixnano>`; the recovery event payload carries `incident_started`; downtime alone never transitions state (incident state is re-read from the store on every observation).
- **Reports** (`internal/reports`): Daily report generation with DST-aware scheduling.
- **Outbox** (`internal/outbox`): Ordered retry queue with expiry and bounded capacity.
- **Matrix Transport** (`internal/matrixtransport`): Encrypted Matrix event delivery via CLI. A room alias (`#room:server`) configured as `agent.room_id` is detected and resolved to a room ID at startup via the homeserver directory endpoint (`alias.go`, homeserver URL/access token from the `matrix-commander-rs` credentials, token never logged); the resolved room ID is persisted back into the config (`internal/config/roomid.go`, wired through `internal/cli/roomalias.go` from `cmd/vshm/main.go` for `run`/`once`/`validate-matrix`/`test-matrix`). Sending always uses the stored room ID; on resolution failure `run`/`once` continue monitoring with delivery fail-closed, while the operator commands exit nonzero.
- **Metrics** (`internal/metrics`): Linux system metrics collection for reporting.
- **Logging** (`internal/logging`): Sanitized, bounded journal logging.

All components share the `internal/model` contracts established in WP-00.

## Storage

`storage.Open(ctx, <statedir>/vshm.db, clock, opts)` takes an exclusive `flock` on `<statedir>/vshm.lock` (a second instance gets `ErrAlreadyRunning`), opens SQLite in WAL mode with a single connection, and creates the fixed v1 schema (`meta`, `observations`, `incidents`, `outbox`) with `CREATE TABLE IF NOT EXISTS`. A `schema_version` other than `1` is rejected. The DB and lock files are mode 0600. Every store method runs in one transaction. Observations, the incident row and outbox events are written atomically. Daily reports are deduplicated through the `outbox.dedupe_key` unique column. At most `MaxPending` (default 1000) rows can be pending: when the limit is exceeded, the oldest are marked `dropped` with reason `queue_full`. `Pending` first expires rows older than `PendingMaxAge` (default 24h). `Prune` deletes observations older than 90 days and finished event rows older than 30 days, in batches of 500. Incidents and report rows are kept. The store never probes free disk space. SQLite errors, including disk-full, are wrapped and returned to the caller, which logs them and continues. The CLI opens the store with package-default options: `[storage]` keys from the config (`pending_max_age`, `min_available_bytes`) are validated but not yet mapped onto `storage.Options` (known limitation: the config's `[storage]` section is not yet mapped onto `storage.Options`, so the CLI uses the package defaults; `min_available_bytes` is no longer used by storage). `vshm status [statedir]` shows the DB size, schema version, observation count and outbox counts per status.

## Deployment

Single C-free binary at `/usr/bin/vshm` (built with `CGO_ENABLED=0 GOOS=linux GOARCH=amd64`,
Go 1.27.3, pinned deps). Supervised by `packaging/vshm.service` installed at
`/usr/lib/systemd/system/vshm.service`: non-root `vshm:vshm`, `ExecStart=/usr/bin/vshm run`,
`Restart=on-failure`/`RestartSec=5s`, `UMask=0077`, `StateDirectory=vshm` (0700),
`ReadWritePaths=/var/lib/vshm`, plus `NoNewPrivileges`, `PrivateTmp`, `ProtectSystem=strict`,
`ProtectHome`, `ProtectKernelTunables/Modules`, `ProtectControlGroups`, `LockPersonality`,
`RestrictSUIDSGID`, `RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6` (AF_UNIX keeps the
read-only system bus reachable; AF_INET/AF_INET6 permit Matrix delivery). Journal is the sole
logging destination. Only systemd supervision restarts the agent; it never remediates monitored
targets. Install/upgrade runbook: `docs/operations.md`. End-to-end acceptance: `tests/e2e_test.go`.
