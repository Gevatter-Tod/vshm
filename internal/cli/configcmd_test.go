package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Gevatter-Tod/vshm/internal/config"
)

const configCmdBase = `[agent]
host_name = "cmd-test"
interval = "1m"
timeout = "10s"

[[checks]]
check_id = "existing-ping"
type = "ping"
host = "192.0.2.1"
`

func writeConfigCmdConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vshm.toml")
	if err := os.WriteFile(path, []byte(configCmdBase), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestAddCheckNonInteractiveFlags: all values via flags, no stdin needed.
func TestAddCheckNonInteractiveFlags(t *testing.T) {
	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer

	args := []string{
		"--type", "http", "--id", "web-health",
		"--url", "https://example.org/health",
		"--expected-status", "200", "--contains", "ok",
		"--interval", "1m", "--timeout", "5s",
		cfgPath,
	}
	if err := AddCheckIO(context.Background(), args, strings.NewReader(""), &out); err != nil {
		t.Fatalf("AddCheckIO: %v", err)
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("mutated config must load: %v", err)
	}
	if !config.HasCheckID(cfg, "web-health") || len(cfg.Checks) != 2 {
		t.Fatalf("want web-health appended, got %v", config.CheckIDs(cfg))
	}
	added := cfg.Checks[1]
	if added.Type != "http" || added.URL != "https://example.org/health" || added.ExpectedStatus != 200 || added.BodyContains != "ok" || added.Interval != "1m" || added.Timeout != "5s" {
		t.Errorf("added check wrong: %+v", added)
	}
	if _, err := os.Stat(cfgPath + ".bak"); err != nil {
		t.Errorf("backup missing: %v", err)
	}
	if !strings.Contains(out.String(), "sudo systemctl restart vshm") {
		t.Errorf("restart reminder missing in output: %q", out.String())
	}
}

// TestAddCheckInteractive: prompts fill every value when no flags are given.
func TestAddCheckInteractive(t *testing.T) {
	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer
	// type, id, url, expected_status, contains, credential_file, secret_file, interval, timeout
	input := "http\nmy-web\nhttps://example.org/health\n\n\n\n\n1m\n5s\n"

	if err := AddCheckIO(context.Background(), []string{cfgPath}, strings.NewReader(input), &out); err != nil {
		t.Fatalf("AddCheckIO: %v", err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !config.HasCheckID(cfg, "my-web") {
		t.Fatalf("want my-web, got %v", config.CheckIDs(cfg))
	}
	if cfg.Checks[1].Interval != "1m" || cfg.Checks[1].Timeout != "5s" {
		t.Errorf("overrides not applied: %+v", cfg.Checks[1])
	}
}

// TestAddCheckInteractiveRepromptsInvalidID: invalid then duplicate then valid id.
func TestAddCheckInteractiveRepromptsInvalidID(t *testing.T) {
	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer
	input := "ping\n-bad\nexisting-ping\ngood-id\n192.0.2.9\n\n\n\n"

	if err := AddCheckIO(context.Background(), []string{cfgPath}, strings.NewReader(input), &out); err != nil {
		t.Fatalf("AddCheckIO: %v", err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !config.HasCheckID(cfg, "good-id") || config.HasCheckID(cfg, "-bad") {
		t.Fatalf("want good-id only as new, got %v", config.CheckIDs(cfg))
	}
}

// TestAddCheckFlagsDuplicateIDFails: duplicate id via flags errors and leaves
// the file untouched.
func TestAddCheckFlagsDuplicateIDFails(t *testing.T) {
	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer
	args := []string{"--type", "ping", "--id", "existing-ping", "--host", "192.0.2.2", cfgPath}
	err := AddCheckIO(context.Background(), args, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("want duplicate error, got %v", err)
	}
	data, _ := os.ReadFile(cfgPath)
	if string(data) != configCmdBase {
		t.Error("file must be unchanged on duplicate id")
	}
}

// TestAddCheckInvalidResultAborts: a flag combination whose result fails
// validate-config (non-SELECT mysql query) must abort without writing.
func TestAddCheckInvalidResultAborts(t *testing.T) {
	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer
	args := []string{"--type", "mysql", "--id", "db", "--host", "h", "--credential-file", "/etc/vshm/secrets/db.ini", "--tls-ca", "/etc/ssl/certs/ca.crt", "--query", "DELETE FROM t", cfgPath}
	err := AddCheckIO(context.Background(), args, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), "aborting without writing") {
		t.Fatalf("want validation abort, got %v", err)
	}
	data, _ := os.ReadFile(cfgPath)
	if string(data) != configCmdBase {
		t.Error("file must be unchanged after aborted add")
	}
}

// TestAddCheckSecretReminder: referencing a credential file prints the
// secrets reminder.
func TestAddCheckSecretReminder(t *testing.T) {
	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer
	args := []string{"--type", "http", "--id", "web-auth", "--url", "https://example.org/health", "--credential-file", "/etc/vshm/secrets/http.ini", cfgPath}
	if err := AddCheckIO(context.Background(), args, strings.NewReader(""), &out); err != nil {
		t.Fatalf("AddCheckIO: %v", err)
	}
	if !strings.Contains(out.String(), "/etc/vshm/secrets/http.ini") || !strings.Contains(out.String(), "never creates or modifies") {
		t.Errorf("secret reminder missing: %q", out.String())
	}
}

// TestRemoveCheck: removes exactly the named check and prints reminders.
func TestRemoveCheck(t *testing.T) {
	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer
	if err := RemoveCheckIO(context.Background(), "existing-ping", cfgPath, &out); err != nil {
		t.Fatalf("RemoveCheckIO: %v", err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Checks) != 0 {
		t.Fatalf("want no checks left, got %v", config.CheckIDs(cfg))
	}
	if !strings.Contains(out.String(), `Removed check "existing-ping"`) || !strings.Contains(out.String(), "sudo systemctl restart vshm") {
		t.Errorf("unexpected output: %q", out.String())
	}
	bak, err := os.ReadFile(cfgPath + ".bak")
	if err != nil || string(bak) != configCmdBase {
		t.Errorf("backup must hold previous content: %v", err)
	}
}

// TestRemoveCheckUnknownIDListsExisting: unknown id fails and lists the ids.
func TestRemoveCheckUnknownIDListsExisting(t *testing.T) {
	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer
	err := RemoveCheckIO(context.Background(), "nope", cfgPath, &out)
	if err == nil || !strings.Contains(err.Error(), `"nope"`) || !strings.Contains(err.Error(), "existing-ping") {
		t.Fatalf("want unknown-id error listing existing ids, got %v", err)
	}
	data, _ := os.ReadFile(cfgPath)
	if string(data) != configCmdBase {
		t.Error("file must be unchanged on unknown id")
	}
}

// TestRemoveCheckRequiresID: missing argument is a usage error.
func TestRemoveCheckRequiresID(t *testing.T) {
	var out bytes.Buffer
	if err := RemoveCheckIO(context.Background(), "", "whatever", &out); err == nil {
		t.Fatal("want usage error for empty check id")
	}
}
