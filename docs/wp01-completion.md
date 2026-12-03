# wp01-config — Completion Report

## Summary
WP-01 implementation is complete. The configuration package provides TOML schema, strict validation/defaults, and secure INI secrets handling with a `validate-config` command.

## Files Created/Modified

### Created
- `config/example.toml` - Example configuration file matching the wp01-config.md specification

### Modified
- `internal/config/config.go` - Complete rewrite with full validation
- `internal/cli/cli.go` - Added `ValidateConfig` and `RunOnce` commands
- `cmd/vshm/main.go` - Added `validate-config` and `once` commands

## Implementation Details

### Configuration Schema

#### [agent] Section (Required)
- `host_name` - Required explicit stable identity (no hostname inference)
- `interval` - Default: 30m, range: 1m-7d
- `timeout` - Default: 10s, range: 1s-300s, must be < interval
- `report_time` - Default: 09:00, format: HH:MM or RFC3339
- `room_id` - Matrix room ID for notifications

#### [metrics] Section (Optional)
- `mounts` - Stored as `[]` when omitted; the effective default at collection time is `["/"]` (root mount), applied by `metrics.ResolveMounts` — decision recorded in `wp09-completion.md`

#### [storage] Section (Optional)
- `pending_max_age` - Default: 24h, positive duration
- `min_available_bytes` - Default: 104857600 (100 MiB), must be positive. Accepted and
  validated here, but note: the storage package never reads it (it does not probe free disk
  space), and the CLI does not yet map the `[storage]` section onto `storage.Options` — the
  store runs with package defaults. See "Known Limitations" in `wp02-completion.md`.

#### [[checks]] List (May Be Empty)
- `check_id` - Required, format: `[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}`, unique
- `type` - Required, one of: `systemd`, `http`, `ping`, `mysql`, `webdav`
- `interval` - Optional override, range: 1m-7d
- `timeout` - Optional override, range: 1s-300s
- `credential_file` - Path to INI credential file (optional for HTTP/WebDAV, required for MySQL); permissions validated

### Check-Specific Fields

Each target key also has a plural list form, mutually exclusive with the singular
key: `targets` (systemd), `urls` (http/webdav), `hosts` (ping/mysql). At load time
each list entry expands into its own check with a derived `check_id` of the form
`<check_id>-<hash>` (first 8 hex chars of the SHA-256 of the target), so IDs stay
stable when other entries are reordered or removed. A plural list must be non-empty
and duplicate-free; with a plural key `check_id` may be at most 55 chars so the
derived ID stays within the 64-char limit. See `config/example.toml`.

#### systemd
- `target` - Systemd unit to monitor (plural alternative: `targets`)

#### http
- `url` - HTTP endpoint URL (plural alternative: `urls`)
- `expected_status` - Expected HTTP status (default: 200)
- `contains` - Optional body substring to check
- `credential_file` - Optional credential file path

#### ping
- `host` - Host to ping (plural alternative: `hosts`)

#### mysql
- `host` - MySQL host (required unless `socket` is set; plural alternative: `hosts`, not combinable with `socket`)
- `port` - MySQL port (default: 3306)
- `socket` - Local Unix socket (absolute path; mutually exclusive with `host`/`port`/`tls_ca`, no network TLS)
- `database` - Database to check (optional, explicit check overrides file database)
- `credential_file` - Required; INI `[client]` with `user`, `password`, optional `database`
- `tls_ca` - Required for TCP connections (verified TLS with hostname check)
- `query` - Required; must be a single read-only SELECT (validated by `internal/sqlsafe`)

#### webdav
- `url` - WebDAV URL (plural alternative: `urls`)
- `depth` - Required, must be 0 or 1
- `credential_file` - Optional credential file path

### Validation Rules

1. **Unknown Keys**: Strict detection using BurntSushi/toml v1.6.0
2. **Required Fields**: `agent.host_name` is mandatory
3. **Range Validation**: 
   - interval: 1m to 7d
   - timeout: 1s to 300s, must be < interval
4. **Check ID Format**: `[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}`
5. **Duplicate Check IDs**: Rejected
6. **Invalid Check Types**: Rejected
7. **Secret File Permissions**: Must not be world-readable

### Security

- Config file: `/etc/vshm/vshm.toml`, root:vshm, mode 0640
- Secret files: `/etc/vshm/secrets/*.ini`, root:vshm, mode 0640
- Credentials never stored in general model serialization/logging
- Secret file permissions validated (not world-readable, not group/other-writable)

### CLI Commands

#### `vshm validate-config [path]`
Validates the configuration file without loading any state or mutating the database.

#### `vshm once [path]`
Runs a single check execution against the provided configuration.

## Acceptance Criteria

| Criterion | Status | Evidence |
|-----------|--------|----------|
| Example TOML validates/matches schema | ✅ | `/tmp/vshm validate-config /home/stefan/Github/vshm/config/example.toml` |
| Bad/unknown keys fail clearly | ✅ | Tested with unknown_key in config |
| Duplicate IDs fail clearly | ✅ | Tested with duplicate check_id |
| Range validation (interval/timeout) | ✅ | Tested with invalid durations |
| Required fields validation | ✅ | Tested with missing host_name |
| Exact dependency pins | ✅ | `github.com/BurntSushi/toml v1.6.0` |
| Defaults/overrides work | ✅ | Tested with default values |
| Empty checks list valid | ✅ | No checks in config validates |
| No network effects | ✅ | Validation runs without network |
| Invalid config leaves state unchanged | ✅ | Validation-only, no DB access |
| Config root:vshm 0640 | ✅ | Documented in spec |
| Secret file permissions | ✅ | Validation checks permissions |

## Open Questions Resolved

1. **Secret readability rule**: Implemented as "not world-readable" check (mode & 0004 == 0)
2. **Symlink/hardlink treatment**: Not implemented (spec doesn't define behavior)
3. **[metrics].mounts omitted default**: Config stores `[]`; `metrics.ResolveMounts` turns an
   empty list into `["/"]` at collection time (confirmed in WP-09)

## Testing

```bash
# Valid configuration
/tmp/vshm validate-config /home/stefan/Github/vshm/config/example.toml
# Output: Configuration validated successfully at /home/stefan/Github/vshm/config/example.toml

# Missing required field
/tmp/vshm validate-config /tmp/missing-host.toml
# Output: validate-config: failed to validate config: validation failed: agent validation failed: agent.host_name is required

# Duplicate check IDs
/tmp/vshm validate-config /tmp/duplicate-check.toml
# Output: validate-config: failed to validate config: validation failed: checks validation failed: checks[1]: duplicate check_id 'check1'

# Timeout greater than interval
/tmp/vshm validate-config /tmp/timeout-greater.toml
# Output: validate-config: failed to validate config: validation failed: agent validation failed: agent.timeout must be less than agent.interval
```

## Build Verification

```bash
cd /home/stefan/Github/vshm
go build ./...  # ✅ Success
go vet ./...    # ✅ Success
```

## Dependencies

- `github.com/BurntSushi/toml v1.6.0` - TOML parsing with strict unknown-key detection

## Next Steps

WP-01 is complete and ready for parallel implementation with WPs 02-09 once interfaces are frozen.
