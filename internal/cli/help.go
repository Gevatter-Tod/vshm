package cli

import (
	"fmt"
	"io"
	"strings"
)

// This file holds the static, embedded help text for the CLI. It is pure
// local text: no config is loaded, no state directory is opened, no network
// access happens, and no secrets or config values ever appear in it.

// commandEntry is one row of the usage overview.
type commandEntry struct {
	usage string
	desc  string
}

// commandEntries lists every command in help-output order. The one-line
// descriptions match the wording in docs/architecture.md and
// docs/operations.md.
var commandEntries = []commandEntry{
	{"validate-config [config]", "schema/values/duplicates/ranges/paths/secret permissions; no network, no send"},
	{"validate-matrix [cli] [config] [room]", "non-sending Matrix compatibility check"},
	{"check [ID] [config]", "named or all checks once; no incident mutation, no send, nothing persisted"},
	{"once [config] [stateDir]", "one full monitoring pass, observations through the incident/outbox pipeline, then exit"},
	{"status [stateDir]", "observations/ages, incidents, outbox counts+reasons, storage fault"},
	{"test-matrix [cli] [room] [message]", "the only sending command: explicit encrypted test"},
	{"run [config] [stateDir]", "foreground agent"},
	{"version", "print the version"},
	{"help [command]", "show this overview, or command-specific help"},
}

// commandHelp holds the per-command usage text keyed by command name.
var commandHelp = map[string]string{
	"validate-config": `Usage: vshm validate-config [config]

Schema/values/duplicates/ranges/paths/secret-permission validation of the
configuration; no network, no send.

Arguments:
  config   config file path (default: /etc/vshm/vshm.toml)

Exit 0 when the configuration is valid, nonzero (sanitized) otherwise.
`,
	"validate-matrix": `Usage: vshm validate-matrix [cli] [config] [room]

Non-sending Matrix compatibility check: CLI present, installed version
supported, E2EE capability verified, account/room configured. A failure
blocks sending only, never monitoring.

Arguments:
  cli      matrix-commander-rs binary path (default: installed default)
  config   config file path (default: /etc/vshm/vshm.toml)
  room     room ID or alias (default: agent.room_id from the config)

Exit 0 when compatible, nonzero when blocked.
`,
	"check": `Usage: vshm check [ID] [config]

Run the named check, or all checks when ID is omitted, once with the
configured timeout as the single absolute deadline.

Arguments:
  ID       check ID (default: all configured checks)
  config   config file path (default: /etc/vshm/vshm.toml)

Behavior: no incident state change, no send, nothing persisted.
Prints one sanitized result line per check plus a summary.
Exit 0 when all run checks passed, nonzero when any failed or the ID is unknown.
`,
	"once": `Usage: vshm once [config] [stateDir]

One full monitoring pass: every check runs exactly once on the worker
pool, observations are recorded through the incident/outbox pipeline
(persisted), one sanitized line per check plus a summary, then exit.
When the pass is done, pending events are delivered immediately
(fail-closed if the Matrix transport is not validated).

Arguments:
  config    config file path (default: /etc/vshm/vshm.toml)
  stateDir  state directory (default: /var/lib/vshm)

Exit 0 after the pass, nonzero on infrastructure error.
`,
	"status": `Usage: vshm status [stateDir]

Show last observations/ages, incidents, pending/delivery/discard outbox
counts and reasons, any storage fault, and DB health.

Arguments:
  stateDir  state directory (default: /var/lib/vshm)

Exit 0 on success, nonzero on error.
`,
	"test-matrix": `Usage: vshm test-matrix [cli] [room] [message]

The only sending command: sends an explicit encrypted test message
through the verified Matrix CLI profile. Requires a validated transport;
nothing is sent when validation fails.

Arguments:
  cli      matrix-commander-rs binary path (default: installed default)
  room     room ID or alias (default: agent.room_id from the config)
  message  message text (default: a fixed test message)

Exit 0 when sent, nonzero on failure.
`,
	"run": `Usage: vshm run [config] [stateDir]

Foreground agent (what systemd runs): all checks run promptly at startup;
failure/recovery messages are sent as soon as they are recorded; the
current-date report is sent immediately once the startup pass completes
(the per-date key prevents duplicates); afterwards checks and reports
follow the configured schedule.

Arguments:
  config    config file path (default: /etc/vshm/vshm.toml)
  stateDir  state directory (default: /var/lib/vshm)

Exit 0 on clean shutdown, nonzero on error or cleanup failure.
`,
	"version": `Usage: vshm version

Print the vshm version and exit 0. Also: vshm -v, vshm --version.
`,
	"help": `Usage: vshm help [command]

Show the usage overview, or command-specific usage when a command is
given. Equivalent forms: vshm --help, vshm -h, vshm <command> --help.
Exit 0.
`,
}

// Commands returns the runnable command names in help-output order.
func Commands() []string {
	names := make([]string, 0, len(commandEntries))
	for _, e := range commandEntries {
		names = append(names, strings.Fields(e.usage)[0])
	}
	return names
}

// IsHelpFlag reports whether s is a help flag (-h or --help).
func IsHelpFlag(s string) bool {
	return s == "-h" || s == "--help"
}

// HasHelpFlag reports whether args contain a help flag.
func HasHelpFlag(args []string) bool {
	for _, a := range args {
		if IsHelpFlag(a) {
			return true
		}
	}
	return false
}

// UnknownFlag returns the first argument in args that looks like a flag
// (starts with '-') but is not a help flag, or "" when all are positional.
func UnknownFlag(args []string) string {
	for _, a := range args {
		if strings.HasPrefix(a, "-") && !IsHelpFlag(a) {
			return a
		}
	}
	return ""
}

// Usage returns the static usage overview text.
func Usage() string {
	var b strings.Builder
	b.WriteString("vshm - Very Simple Host Monitor\n\n")
	b.WriteString("Usage:\n  vshm <command> [arguments]\n\n")
	b.WriteString("Commands:\n")
	width := 0
	for _, e := range commandEntries {
		if len(e.usage) > width {
			width = len(e.usage)
		}
	}
	for _, e := range commandEntries {
		fmt.Fprintf(&b, "  %-*s  %s\n", width, e.usage, e.desc)
	}
	b.WriteString("\nOptions:\n  -h, --help  show help (also: vshm help, vshm <command> --help)\n\n")
	b.WriteString("Default paths: config /etc/vshm/vshm.toml, state /var/lib/vshm.\n")
	b.WriteString("Unknown commands and flags print this overview to stderr and exit nonzero.\n")
	return b.String()
}

// CommandUsage returns the command-specific help text and whether name is a
// known command.
func CommandUsage(name string) (string, bool) {
	text, ok := commandHelp[name]
	return text, ok
}

// PrintUsage writes the usage overview to w.
func PrintUsage(w io.Writer) {
	fmt.Fprint(w, Usage())
}

// PrintCommandUsage writes the command-specific help for name to w and
// returns true; it returns false when name is not a known command.
func PrintCommandUsage(w io.Writer, name string) bool {
	text, ok := CommandUsage(name)
	if !ok {
		return false
	}
	fmt.Fprint(w, text)
	return true
}
