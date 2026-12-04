package cli

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Gevatter-Tod/vshm/internal/config"
)

const configCmdBase = `[agent]
host_name = \"cmd-test\"
interval = \"1m\"
timeout = \"10s\"

[[checks]]
check_id = \"existing-ping\"
type = \"ping\"
host = \"192.0.2.1\"
`

const configCmdPluralBase = `[agent]
host_name = \"cmd-test\"

[[checks]]
check_id = \"gateways\"
type = \"ping\"
hosts = [\"192.0.2.1\", \"192.0.2.2\"]
`

func writeConfigCmdConfig(t *testing.T) string {
	t.Helper()
	return writeConfigCmdConfigContent(t, configCmdBase)
}

func writeConfigCmdConfigContent(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), \"vshm.toml\")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestAddCheckNonInteractiveFlags: all values via flags, no stdin needed.
func TestAddCheckNonInteractiveFlags(t *testing.T) {
	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer

	args := []string{
		\"--type\", \"http\", \"--id\", \"web-health\",
		\"--url\", \"https://example.org/health\",
		\"--expected-status\", \"200\", \"--contains\", \"ok\",
		\"--interval\", \"1m\", \"--timeout\", \"5s\",
		cfgPath,
	}
	if err := AddCheckIO(context.Background(), args, strings.NewReader(\"\"), &out); err != nil {
		t.Fatalf(\"AddCheckIO: %v\", err)
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf(\"mutated config must load: %v\", err)
	}
	if !config.HasCheckID(cfg, \"web-health\") || len(cfg.Checks) != 2 {
		t.Fatalf(\"want web-health appended, got %v\", config.CheckIDs(cfg))
	}
	added := cfg.Checks[1]
	if added.Type != \"http\" || added.URL != \"https://example.org/health\" || added.ExpectedStatus != 200 || added.BodyContains != \"ok\" || added.Interval != \"1m\" || added.Timeout != \"5s\" {
		t.Errorf(\"added check wrong: %+v\", added)
	}
	if _, err := os.Stat(cfgPath + \".bak\"); err != nil {
		t.Errorf(\"backup missing: %v\", err)
	}
	if !strings.Contains(out.String(), \"sudo systemctl restart vshm\") {
		t.Errorf(\"restart reminder missing in output: %q\", out.String())
	}
}

// TestAddCheckPluralURLsFlag: a comma-separated --urls list becomes a plural
// entry that expands into derived per-target check ids. Both URLs answer 204,
// so the expected_status is autodiscovered and written into the entry.
func TestAddCheckPluralURLsFlag(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	urlA, urlB := srv.URL+\"/a\", srv.URL+\"/b\"

	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer

	args := []string{\"--type\", \"http\", \"--id\", \"sites\", \"--urls\", urlA + \", \" + urlB, cfgPath}
	if err := AddCheckIO(context.Background(), args, strings.NewReader(\"\"), &out); err != nil {
		t.Fatalf(\"AddCheckIO: %v\", err)
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	wantURLs := \"urls = [\" + strconv.Quote(urlA) + \", \" + strconv.Quote(urlB) + \"]\"
	if !strings.Contains(string(data), wantURLs) {
		t.Errorf(\"plural urls not written: %s\", data)
	}
	if !strings.Contains(string(data), \"expected_status = 204\") {
		t.Errorf(\"autodiscovered expected_status not written: %s\", data)
	}
	if !strings.Contains(out.String(), \"autodiscovered expected_status = 204\") {
		t.Errorf(\"autodiscovery notice missing in output: %q\", out.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Checks) != 3 { // existing-ping + 2 derived
		t.Fatalf(\"want 3 expanded checks, got %v\", config.CheckIDs(cfg))
	}
	for _, id := range config.CheckIDs(cfg) {
		if id == \"sites\" {
			t.Errorf(\"base id must expand to derived ids: %v\", config.CheckIDs(cfg))
		}
		if strings.HasPrefix(id, \"sites-\") && len(id) != len(\"sites-\")+8 {
			t.Errorf(\"derived id must be <id>-<8 hex>: %q\", id)
		}
	}
	for _, c := range cfg.Checks {
		if strings.HasPrefix(c.CheckID, \"sites-\") && c.ExpectedStatus != 204 {
			t.Errorf(\"derived check must carry the learned expected_status: %+v\", c)
		}
	}
}

// TestAddCheckSingularAndPluralFlagConflict: --url with --urls is rejected.
func TestAddCheckSingularAndPluralFlagConflict(t *testing.T) {
	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer
	args := []string{\"--type\", \"http\", \"--id\", \"x\", \"--url\", \"https://a.example\", \"--urls\", \"https://b.example\", cfgPath}
	err := AddCheckIO(context.Background(), args, strings.NewReader(\"\"), &out)
	if err == nil || !strings.Contains(err.Error(), \"mutually exclusive\") {
		t.Fatalf(\"want mutual-exclusion error, got %v\", err)
	}
}

// TestAddCheckInteractive: prompts fill every value when no flags are given.
// The empty expected_status answer triggers autodiscovery against the local
// test server (200), which lands in the config.
func TestAddCheckInteractive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer
	// type, id, urls(empty), url, expected_status(empty = autodiscover), contains, credential_file, secret_file, interval, timeout
	input := \"http\\nmy-web\\n\\n\" + srv.URL + \"/health\\n\\n\\n\\n\\n1m\\n5s\\n\"

	if err := AddCheckIO(context.Background(), []string{cfgPath}, strings.NewReader(input), &out); err != nil {
		t.Fatalf(\"AddCheckIO: %v\", err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !config.HasCheckID(cfg, \"my-web\") {
		t.Fatalf(\"want my-web, got %v\", config.CheckIDs(cfg))
	}
	if cfg.Checks[1].Interval != \"1m\" || cfg.Checks[1].Timeout != \"5s\" {
		t.Errorf(\"overrides not applied: %+v\", cfg.Checks[1])
	}
	if cfg.Checks[1].ExpectedStatus != 200 {
		t.Errorf(\"want autodiscovered expected_status 200, got %+v\", cfg.Checks[1])
	}
}

// TestAddCheckInteractiveRepromptsInvalidID: invalid then duplicate then valid id.
func TestAddCheckInteractiveRepromptsInvalidID(t *testing.T) {
	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer
	input := \"ping\\n-bad\\nexisting-ping\\ngood-id\\n\\n192.0.2.9\\n\\n\\n\\n\"

	if err := AddCheckIO(context.Background(), []string{cfgPath}, strings.NewReader(input), &out); err != nil {
		t.Fatalf(\"AddCheckIO: %v\", err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !config.HasCheckID(cfg, \"good-id\") || config.HasCheckID(cfg, \"-bad\") {
		t.Fatalf(\"want good-id only as new, got %v\", config.CheckIDs(cfg))
	}
}

// TestAddCheckFlagsDuplicateIDFails: duplicate id via flags errors and leaves
// the file untouched.
func TestAddCheckFlagsDuplicateIDFails(t *testing.T) {
	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer
	args := []string{\"--type\", \"ping\", \"--id\", \"existing-ping\", \"--host\", \"192.0.2.2\", cfgPath}
	err := AddCheckIO(context.Background(), args, strings.NewReader(\"\"), &out)
	if err == nil || !strings.Contains(err.Error(), \"already exists\") {
		t.Fatalf(\"want duplicate error, got %v\", err)
	}
	data, _ := os.ReadFile(cfgPath)
	if string(data) != configCmdBase {
		t.Error(\"file must be unchanged on duplicate id\")
	}
}

// TestAddCheckInvalidResultAborts: a flag combination whose result fails
// validate-config (non-SELECT mysql query) must abort without writing.
func TestAddCheckInvalidResultAborts(t *testing.T) {
	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer
	args := []string{\"--type\", \"mysql\", \"--id\", \"db\", \"--host\", \"h\", \"--credential-file\", \"/etc/vshm/secrets/db.ini\", \"--tls-ca\", \"/etc/ssl/certs/ca.crt\", \"--query\", \"DELETE FROM t\", cfgPath}
	err := AddCheckIO(context.Background(), args, strings.NewReader(\"\"), &out)
	if err == nil || !strings.Contains(err.Error(), \"aborting without writing\") {
		t.Fatalf(\"want validation abort, got %v\", err)
	}
	data, _ := os.ReadFile(cfgPath)
	if string(data) != configCmdBase {
		t.Error(\"file must be unchanged after aborted add\")
	}
}

// TestAddCheckSecretReminder: referencing a credential file prints the
// secrets reminder.
func TestAddCheckSecretReminder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer
	args := []string{\"--type\", \"http\", \"--id\", \"web-auth\", \"--url\", srv.URL + \"/health\", \"--credential-file\", \"/etc/vshm/secrets/http.ini\", cfgPath}
	if err := AddCheckIO(context.Background(), args, strings.NewReader(\"\"), &out); err != nil {
		t.Fatalf(\"AddCheckIO: %v\", err)
	}
	if !strings.Contains(out.String(), \"/etc/vshm/secrets/http.ini\") || !strings.Contains(out.String(), \"never creates or modifies\") {
		t.Errorf(\"secret reminder missing: %q\", out.String())
	}
}

// TestRemoveCheck: removes exactly the named check and prints reminders.
func TestRemoveCheck(t *testing.T) {
	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer
	if err := RemoveCheckIO(context.Background(), \"existing-ping\", cfgPath, &out); err != nil {
		t.Fatalf(\"RemoveCheckIO: %v\", err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Checks) != 0 {
		t.Fatalf(\"want no checks left, got %v\", config.CheckIDs(cfg))
	}
	if !strings.Contains(out.String(), `Removed check \"existing-ping\"`) || !strings.Contains(out.String(), \"sudo systemctl restart vshm\") {
		t.Errorf(\"unexpected output: %q\", out.String())
	}
	bak, err := os.ReadFile(cfgPath + \".bak\")
	if err != nil || string(bak) != configCmdBase {
		t.Errorf(\"backup must hold previous content: %v\", err)
	}
}

// TestRemoveCheckPluralEntryByBaseID: a plural-list entry is removed as a
// whole via its base check_id.
func TestRemoveCheckPluralEntryByBaseID(t *testing.T) {
	cfgPath := writeConfigCmdConfigContent(t, configCmdPluralBase)
	var out bytes.Buffer
	if err := RemoveCheckIO(context.Background(), \"gateways\", cfgPath, &out); err != nil {
		t.Fatalf(\"RemoveCheckIO: %v\", err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Checks) != 0 {
		t.Fatalf(\"want the plural entry removed, got %v\", config.CheckIDs(cfg))
	}
	data, _ := os.ReadFile(cfgPath)
	if strings.Contains(string(data), \"hosts =\") {
		t.Error(\"hosts list must be gone from the file\")
	}
}

// TestRemoveCheckUnknownIDListsExisting: unknown id fails and lists the raw ids.
func TestRemoveCheckUnknownIDListsExisting(t *testing.T) {
	cfgPath := writeConfigCmdConfigContent(t, configCmdPluralBase)
	var out bytes.Buffer
	err := RemoveCheckIO(context.Background(), \"nope\", cfgPath, &out)
	if err == nil || !strings.Contains(err.Error(), `\"nope\"`) || !strings.Contains(err.Error(), \"gateways\") {
		t.Fatalf(\"want unknown-id error listing raw ids, got %v\", err)
	}
	data, _ := os.ReadFile(cfgPath)
	if string(data) != configCmdPluralBase {
		t.Error(\"file must be unchanged on unknown id\")
	}
}

// TestRemoveCheckRequiresID: missing argument is a usage error.
func TestRemoveCheckRequiresID(t *testing.T) {
	var out bytes.Buffer
	if err := RemoveCheckIO(context.Background(), \"\", \"whatever\", &out); err == nil {
		t.Fatal(\"want usage error for empty check id\")
	}
}

// TestHelpListsConfigCommands: the new commands appear in the usage overview
// and have command-specific help.
func TestHelpListsConfigCommands(t *testing.T) {
	for _, cmd := range []string{\"add-check\", \"remove-check\"} {
		if _, ok := CommandUsage(cmd); !ok {
			t.Errorf(\"command %q missing from command help\", cmd)
		}
		found := false
		for _, c := range Commands() {
			if c == cmd {
				found = true
			}
		}
		if !found {
			t.Errorf(\"command %q missing from Commands()\", cmd)
		}
	}
	if !strings.Contains(Usage(), \"add-check\") || !strings.Contains(Usage(), \"remove-check\") {
		t.Error(\"usage overview must list add-check and remove-check\")
	}
	if !TakesFlags(\"add-check\") || TakesFlags(\"run\") {
		t.Error(\"TakesFlags wrong\")
	}
}

// newStatusServer starts a test server that answers every request with code.
func newStatusServer(t *testing.T, code int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestAddCheckHTTPAutodiscoverNon200: without --expected-status the actually
// returned code (204) is learned and written into the config.
func TestAddCheckHTTPAutodiscoverNon200(t *testing.T) {
	srv := newStatusServer(t, http.StatusNoContent)
	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer

	args := []string{\"--type\", \"http\", \"--id\", \"web-health\", \"--url\", srv.URL + \"/health\", cfgPath}
	if err := AddCheckIO(context.Background(), args, strings.NewReader(\"\"), &out); err != nil {
		t.Fatalf(\"AddCheckIO: %v\", err)
	}
	data, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(data), \"expected_status = 204\") {
		t.Errorf(\"learned expected_status not written: %s\", data)
	}
	if !strings.Contains(out.String(), \"autodiscovered expected_status = 204\") {
		t.Errorf(\"autodiscovery notice missing: %q\", out.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Checks[1].ExpectedStatus != 204 {
		t.Errorf(\"want ExpectedStatus 204, got %+v\", cfg.Checks[1])
	}
}

// TestAddCheckHTTPAutodiscoverFollowsRedirect: the learned code is the final
// status after redirects, not the intermediate one.
func TestAddCheckHTTPAutodiscoverFollowsRedirect(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc(\"/old\", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, \"/final\", http.StatusFound)
	})
	mux.HandleFunc(\"/final\", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer
	args := []string{\"--type\", \"http\", \"--id\", \"redir\", \"--url\", srv.URL + \"/old\", cfgPath}
	if err := AddCheckIO(context.Background(), args, strings.NewReader(\"\"), &out); err != nil {
		t.Fatalf(\"AddCheckIO: %v\", err)
	}
	data, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(data), \"expected_status = 200\") {
		t.Errorf(\"want learned final status 200 after redirect, got: %s\", data)
	}
}

// TestAddCheckHTTPNegativeStatusNonInteractive: a negative code (404) is
// reported as a failed test; non-interactively nothing is learned and the
// check is added without expected_status (runtime default 200).
func TestAddCheckHTTPNegativeStatusNonInteractive(t *testing.T) {
	srv := newStatusServer(t, http.StatusNotFound)
	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer

	args := []string{\"--type\", \"http\", \"--id\", \"missing\", \"--url\", srv.URL + \"/gone\", cfgPath}
	if err := AddCheckIO(context.Background(), args, strings.NewReader(\"\"), &out); err != nil {
		t.Fatalf(\"AddCheckIO: %v\", err)
	}
	data, _ := os.ReadFile(cfgPath)
	if strings.Contains(string(data), \"expected_status\") {
		t.Errorf(\"no expected_status may be written for a negative code: %s\", data)
	}
	if !strings.Contains(out.String(), \"HTTP 404\") || !strings.Contains(out.String(), \"test failed\") {
		t.Errorf(\"failure must be reported: %q\", out.String())
	}
	if !strings.Contains(out.String(), \"default 200\") {
		t.Errorf(\"fallback notice missing: %q\", out.String())
	}
}

// TestAddCheckHTTPNegativeStatusInteractiveManual: after a failed probe
// (404) the interactive user can enter the code manually.
func TestAddCheckHTTPNegativeStatusInteractiveManual(t *testing.T) {
	srv := newStatusServer(t, http.StatusNotFound)
	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer

	args := []string{\"--type\", \"http\", \"--id\", \"manual\", \"--url\", srv.URL + \"/gone\", cfgPath}
	// urls, expected_status, contains, credential_file, secret_file, interval, timeout (all empty), then manual entry
	input := \"\\n\\n\\n\\n\\n\\n\\n302\\n\"
	if err := AddCheckIO(context.Background(), args, strings.NewReader(input), &out); err != nil {
		t.Fatalf(\"AddCheckIO: %v\", err)
	}
	data, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(data), \"expected_status = 302\") {
		t.Errorf(\"manually entered expected_status not written: %s\", data)
	}
	if !strings.Contains(out.String(), \"manually entered expected_status = 302\") {
		t.Errorf(\"manual-entry notice missing: %q\", out.String())
	}
}

// TestAddCheckHTTPProbeFailureInteractiveAbort: after a failed probe the
// interactive user can stop the configuration of this check; nothing is written.
func TestAddCheckHTTPProbeFailureInteractiveAbort(t *testing.T) {
	srv := newStatusServer(t, http.StatusNotFound)
	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer

	args := []string{\"--type\", \"http\", \"--id\", \"abort-me\", \"--url\", srv.URL + \"/gone\", cfgPath}
	input := \"\\n\\n\\n\\n\\n\\n\\nabort\\n\"
	err := AddCheckIO(context.Background(), args, strings.NewReader(input), &out)
	if err == nil || !strings.Contains(err.Error(), \"aborted\") {
		t.Fatalf(\"want abort error, got %v\", err)
	}
	data, _ := os.ReadFile(cfgPath)
	if string(data) != configCmdBase {
		t.Error(\"file must be unchanged after abort\")
	}
}

// TestAddCheckHTTPExplicitStatusSkipsProbe: an explicit --expected-status
// wins and no live probe is performed.
func TestAddCheckHTTPExplicitStatusSkipsProbe(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)

	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer
	args := []string{\"--type\", \"http\", \"--id\", \"explicit\", \"--url\", srv.URL, \"--expected-status\", \"204\", cfgPath}
	if err := AddCheckIO(context.Background(), args, strings.NewReader(\"\"), &out); err != nil {
		t.Fatalf(\"AddCheckIO: %v\", err)
	}
	if hits != 0 {
		t.Errorf(\"explicit --expected-status must skip the probe, got %d hits\", hits)
	}
	data, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(data), \"expected_status = 204\") {
		t.Errorf(\"explicit expected_status not written: %s\", data)
	}
	if strings.Contains(out.String(), \"autodiscovered\") {
		t.Errorf(\"no autodiscovery expected with explicit status: %q\", out.String())
	}
}

// TestAddCheckHTTPConnErrorNonInteractive: a connection error stores no bogus
// baseline; the failure is reported and the check is added without
// expected_status.
func TestAddCheckHTTPConnErrorNonInteractive(t *testing.T) {
	l, err := net.Listen(\"tcp\", \"127.0.0.1:0\")
	if err != nil {
		t.Fatal(err)
	}
	deadURL := \"http://\" + l.Addr().String() + \"/\"
	l.Close()

	cfgPath := writeConfigCmdConfig(t)
	var out bytes.Buffer
	args := []string{\"--type\", \"http\", \"--id\", \"down\", \"--url\", deadURL, cfgPath}
	if err := AddCheckIO(context.Background(), args, strings.NewReader(\"\"), &out); err != nil {
		t.Fatalf(\"AddCheckIO: %v\", err)
	}
	data, _ := os.ReadFile(cfgPath)
	if strings.Contains(string(data), \"expected_status\") {
		t.Errorf(\"no baseline may be learned from a connection error: %s\", data)
	}
	if !strings.Contains(out.String(), \"no HTTP response\") || !strings.Contains(out.String(), \"test failed\") {
		t.Errorf(\"connection failure must be reported: %q\", out.String())
	}
}
