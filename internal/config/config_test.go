package config

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// derivedIDForTest mirrors derivedCheckID so tests can pin the derived id format.
func derivedIDForTest(base, target string) string {
	sum := sha256.Sum256([]byte(target))
	return base + "-" + hex.EncodeToString(sum[:])[:8]
}

const testConfigTOML = `
[agent]
host_name = "test-host"
interval = "1m"
timeout = "10s"
report_time = "09:00"
room_id = "!room:example.org"

[[checks]]
check_id = "systemd-check"
type = "systemd"
target = "caddy.service"

[[checks]]
check_id = "http-check"
type = "http"
url = "https://example.org/health"
expected_status = 200
contains = "ok"

[[checks]]
check_id = "ping-check"
type = "ping"
host = "192.0.2.1"
`

func TestLoadParsesCheckKeys(t *testing.T) {
	cfg, err := Load(writeTempConfig(t, testConfigTOML))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Checks) != 3 {
		t.Fatalf("expected 3 checks, got %d", len(cfg.Checks))
	}
	sd := cfg.Checks[0]
	if sd.Target != "caddy.service" {
		t.Errorf("systemd target not parsed: %q", sd.Target)
	}
	hc := cfg.Checks[1]
	if hc.BodyContains != "ok" {
		t.Errorf("http contains not parsed into BodyContains: %q", hc.BodyContains)
	}
	if hc.ExpectedStatus != 200 || hc.URL != "https://example.org/health" {
		t.Errorf("http fields wrong: %+v", hc)
	}
	if cfg.Checks[2].Host != "192.0.2.1" {
		t.Errorf("ping host not parsed: %q", cfg.Checks[2].Host)
	}
	if err := Validate(cfg); err != nil {
		t.Errorf("valid config rejected: %v", err)
	}
}

func TestValidateRequiresSystemdTarget(t *testing.T) {
	cfg, err := Load(writeTempConfig(t, `
[agent]
host_name = "test-host"

[[checks]]
check_id = "systemd-check"
type = "systemd"
`))
	if err != nil {
		t.Fatal(err)
	}
	err = Validate(cfg)
	if err == nil {
		t.Fatal("expected validation error for missing systemd target")
	}
	if !strings.Contains(err.Error(), "target is required for systemd checks") {
		t.Errorf("unexpected error: %v", err)
	}
}

func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vshm.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestValidateMySQLCheckValid(t *testing.T) {
	cfg, err := Load(writeTempConfig(t, `
[agent]
host_name = "test-host"

[[checks]]
check_id = "db-readiness"
type = "mysql"
host = "db.example.org"
port = 3306
database = "app"
credential_file = "/etc/vshm/secrets/db.ini"
tls_ca = "/etc/ssl/certs/ca-certificates.crt"
query = "SELECT 1;"

[[checks]]
check_id = "db-local"
type = "mysql"
socket = "/run/mysqld/mysqld.sock"
credential_file = "/etc/vshm/secrets/db-local.ini"
query = "SELECT 1"
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(cfg); err != nil {
		t.Fatalf("valid mysql config rejected: %v", err)
	}
	mc := cfg.Checks[0]
	if mc.Port != 3306 || mc.Database != "app" || mc.TLSCA == "" || mc.Query != "SELECT 1;" {
		t.Errorf("mysql fields not parsed: %+v", mc)
	}
	if cfg.Checks[1].Socket != "/run/mysqld/mysqld.sock" {
		t.Errorf("socket not parsed: %+v", cfg.Checks[1])
	}
}

func TestValidateMySQLCheckErrors(t *testing.T) {
	base := `
[agent]
host_name = "test-host"

[[checks]]
check_id = "db"
type = "mysql"
%s
`
	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{"missing query", `host = "h"` + "\n" + `credential_file = "/etc/vshm/secrets/x.ini"` + "\n" + `tls_ca = "/etc/ssl/certs/ca.crt"`, "query is required"},
		{"bad query DML", `host = "h"` + "\n" + `credential_file = "/etc/vshm/secrets/x.ini"` + "\n" + `tls_ca = "/etc/ssl/certs/ca.crt"` + "\n" + `query = "DELETE FROM t"`, "invalid query"},
		{"bad query multi", `host = "h"` + "\n" + `credential_file = "/etc/vshm/secrets/x.ini"` + "\n" + `tls_ca = "/etc/ssl/certs/ca.crt"` + "\n" + `query = "SELECT 1; SELECT 2"`, "invalid query"},
		{"missing credential_file", `host = "h"` + "\n" + `tls_ca = "/etc/ssl/certs/ca.crt"` + "\n" + `query = "SELECT 1"`, "credential_file is required"},
		{"missing host and socket", `credential_file = "/etc/vshm/secrets/x.ini"` + "\n" + `tls_ca = "/etc/ssl/certs/ca.crt"` + "\n" + `query = "SELECT 1"`, "host is required"},
		{"TCP without tls_ca", `host = "h"` + "\n" + `credential_file = "/etc/vshm/secrets/x.ini"` + "\n" + `query = "SELECT 1"`, "tls_ca is required"},
		{"port out of range", `host = "h"` + "\n" + `port = 70000` + "\n" + `credential_file = "/etc/vshm/secrets/x.ini"` + "\n" + `tls_ca = "/etc/ssl/certs/ca.crt"` + "\n" + `query = "SELECT 1"`, "port must be between"},
		{"socket not absolute", `socket = "run/mysqld.sock"` + "\n" + `credential_file = "/etc/vshm/secrets/x.ini"` + "\n" + `query = "SELECT 1"`, "socket must be an absolute path"},
		{"socket plus tls_ca", `socket = "/run/mysqld/mysqld.sock"` + "\n" + `tls_ca = "/etc/ssl/certs/ca.crt"` + "\n" + `credential_file = "/etc/vshm/secrets/x.ini"` + "\n" + `query = "SELECT 1"`, "tls_ca must not be set when socket is used"},
		{"socket plus host", `socket = "/run/mysqld/mysqld.sock"` + "\n" + `host = "h"` + "\n" + `credential_file = "/etc/vshm/secrets/x.ini"` + "\n" + `query = "SELECT 1"`, "host must not be set when socket is used"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(writeTempConfig(t, fmt.Sprintf(base, tc.body)))
			if err != nil {
				t.Fatal(err)
			}
			err = Validate(cfg)
			if err == nil {
				t.Fatalf("expected validation error containing %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestValidateWebDAVCheckValid(t *testing.T) {
	cfg, err := Load(writeTempConfig(t, `
[agent]
host_name = "test-host"

[[checks]]
check_id = "dav-https"
type = "webdav"
url = "https://dav.example.org/dav"
depth = 1
credential_file = "/etc/vshm/secrets/webdav.ini"

[[checks]]
check_id = "dav-http-plain"
type = "webdav"
url = "http://127.0.0.1:8080/dav"
depth = 0
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(cfg); err != nil {
		t.Fatalf("valid webdav config rejected: %v", err)
	}
	if cfg.Checks[0].Depth != 1 || cfg.Checks[1].Depth != 0 {
		t.Errorf("depth not parsed: %+v / %+v", cfg.Checks[0], cfg.Checks[1])
	}
}

func TestValidateWebDAVCheckErrors(t *testing.T) {
	base := `
[agent]
host_name = "test-host"

[[checks]]
check_id = "dav"
type = "webdav"
%s
`
	cases := []struct {
		name    string
		body    string
		wantErr string
	}{
		{"missing url", `depth = 1`, "url is required for webdav checks"},
		{"bad scheme", `url = "ftp://example.com/dav"` + "\n" + `depth = 1`, "scheme must be http or https"},
		{"relative url", `url = "/dav"` + "\n" + `depth = 1`, "valid absolute"},
		{"depth 2", `url = "https://example.com/dav"` + "\n" + `depth = 2`, "depth must be 0 or 1"},
		{"depth -1", `url = "https://example.com/dav"` + "\n" + `depth = -1`, "depth must be 0 or 1"},
		{"credentials over http", `url = "http://example.com/dav"` + "\n" + `depth = 1` + "\n" + `credential_file = "/etc/vshm/secrets/webdav.ini"`, "only permitted with HTTPS"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(writeTempConfig(t, fmt.Sprintf(base, tc.body)))
			if err != nil {
				t.Fatal(err)
			}
			err = Validate(cfg)
			if err == nil {
				t.Fatalf("expected validation error containing %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestLoadRejectsUnknownKeys(t *testing.T) {
	base := "[agent]\nhost_name = \"h\"\n"
	cases := []struct {
		name string
		body string
	}{
		{"top-level", base + "bogus_key = 1\n"},
		{"agent section", "[agent]\nhost_name = \"h\"\nbogus_agent_key = 1\n"},
		{"check entry", base + "[[checks]]\ncheck_id = \"c\"\ntype = \"ping\"\nhost = \"127.0.0.1\"\nbogus_check_key = 1\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTempConfig(t, tc.body))
			if err == nil {
				t.Fatal("expected unknown-key error")
			}
			if !strings.Contains(err.Error(), "unknown keys") {
				t.Fatalf("error %q does not mention unknown keys", err)
			}
		})
	}
}

func TestLoadAcceptsExampleConfig(t *testing.T) {
	cfg, err := Load("../../config/example.toml")
	if err != nil {
		t.Fatalf("example.toml must load: %v", err)
	}
	if err := Validate(cfg); err != nil {
		t.Fatalf("example.toml must validate: %v", err)
	}
}

func TestLoadExpandsPluralTargets(t *testing.T) {
	cfg, err := Load(writeTempConfig(t, `
[agent]
host_name = "test-host"

[[checks]]
check_id = "http-multi"
type = "http"
urls = ["https://example.com/health", "https://example.org/health"]
expected_status = 200

[[checks]]
check_id = "ping-multi"
type = "ping"
hosts = ["192.0.2.1", "192.0.2.2", "example.com"]

[[checks]]
check_id = "systemd-multi"
type = "systemd"
targets = ["caddy.service", "multi-user.target"]

[[checks]]
check_id = "dav-multi"
type = "webdav"
urls = ["https://dav.example.org/dav"]
depth = 1

[[checks]]
check_id = "db-multi"
type = "mysql"
hosts = ["db1.example.org", "db2.example.org"]
credential_file = "/etc/vshm/secrets/db.ini"
tls_ca = "/etc/ssl/certs/ca-certificates.crt"
query = "SELECT 1"
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Checks) != 10 {
		t.Fatalf("expected 10 expanded checks, got %d", len(cfg.Checks))
	}
	want := []struct {
		base, typ, target string
	}{
		{"http-multi", "http", "https://example.com/health"},
		{"http-multi", "http", "https://example.org/health"},
		{"ping-multi", "ping", "192.0.2.1"},
		{"ping-multi", "ping", "192.0.2.2"},
		{"ping-multi", "ping", "example.com"},
		{"systemd-multi", "systemd", "caddy.service"},
		{"systemd-multi", "systemd", "multi-user.target"},
		{"dav-multi", "webdav", "https://dav.example.org/dav"},
		{"db-multi", "mysql", "db1.example.org"},
		{"db-multi", "mysql", "db2.example.org"},
	}
	for i, w := range want {
		c := cfg.Checks[i]
		wantID := derivedIDForTest(w.base, w.target)
		if c.CheckID != wantID || c.Type != w.typ {
			t.Errorf("checks[%d]: expected id=%q type=%q, got id=%q type=%q", i, wantID, w.typ, c.CheckID, c.Type)
		}
		got := c.URL
		if w.typ == "ping" || w.typ == "mysql" {
			got = c.Host
		}
		if w.typ == "systemd" {
			got = c.Target
		}
		if got != w.target {
			t.Errorf("checks[%d] %q: singular target = %q, want %q", i, c.CheckID, got, w.target)
		}
		if len(c.URLs) != 0 || len(c.Hosts) != 0 || len(c.Targets) != 0 {
			t.Errorf("checks[%d] %q: plural fields not cleared: %+v", i, c.CheckID, c)
		}
	}
	if err := Validate(cfg); err != nil {
		t.Errorf("expanded config rejected: %v", err)
	}
}

func TestLoadPluralTargetIDsAreOrderStable(t *testing.T) {
	load := func(urls string) map[string]string {
		cfg, err := Load(writeTempConfig(t, `
[agent]
host_name = "test-host"

[[checks]]
check_id = "web"
type = "http"
urls = [`+urls+`]
`))
		if err != nil {
			t.Fatal(err)
		}
		ids := make(map[string]string, len(cfg.Checks))
		for _, c := range cfg.Checks {
			ids[c.CheckID] = c.URL
		}
		return ids
	}
	a := load(`"https://a.example", "https://b.example", "https://c.example"`)
	b := load(`"https://c.example", "https://a.example", "https://b.example"`)
	c := load(`"https://a.example", "https://c.example"`)
	if len(a) != 3 || len(b) != 3 || len(c) != 2 {
		t.Fatalf("unexpected expansion sizes: %d %d %d", len(a), len(b), len(c))
	}
	for id, url := range a {
		if b[id] != url {
			t.Errorf("reordering changed id %q: url %q -> %q", id, url, b[id])
		}
	}
	delete(a, derivedIDForTest("web", "https://b.example"))
	for id, url := range a {
		if c[id] != url {
			t.Errorf("removing an entry changed id %q: url %q -> %q", id, url, c[id])
		}
	}
}

func TestLoadPluralTargetErrors(t *testing.T) {
	base := `
[agent]
host_name = "test-host"

[[checks]]
check_id = "c"
type = "%s"
%s
`
	cases := []struct {
		name    string
		typ     string
		body    string
		wantErr string
	}{
		{"url and urls", "http", "url = \"https://a.example\"\nurls = [\"https://b.example\"]", "url and urls are mutually exclusive"},
		{"host and hosts", "ping", "host = \"a\"\nhosts = [\"b\"]", "host and hosts are mutually exclusive"},
		{"target and targets", "systemd", "target = \"a.service\"\ntargets = [\"b.service\"]", "target and targets are mutually exclusive"},
		{"urls on ping", "ping", "host = \"a\"\nurls = [\"https://a.example\"]", "urls is only valid for http and webdav checks"},
		{"hosts on http", "http", "url = \"https://a.example\"\nhosts = [\"b\"]", "hosts is only valid for ping and mysql checks"},
		{"targets on ping", "ping", "host = \"a\"\ntargets = [\"b.service\"]", "targets is only valid for systemd checks"},
		{"hosts with socket", "mysql", "hosts = [\"db1\", \"db2\"]\nsocket = \"/run/mysqld/mysqld.sock\"\ncredential_file = \"/etc/vshm/secrets/x.ini\"\nquery = \"SELECT 1\"", "hosts must not be set when socket is used"},
		{"duplicate entry in urls", "http", "urls = [\"https://a.example\", \"https://a.example\"]", "duplicate entry \"https://a.example\" in urls"},
		{"duplicate entry in hosts", "ping", "hosts = [\"a\", \"b\", \"a\"]", "duplicate entry \"a\" in hosts"},
		{"empty urls", "http", "urls = []", "urls must not be empty"},
		{"empty hosts", "ping", "hosts = []", "hosts must not be empty"},
		{"empty targets", "systemd", "targets = []", "targets must not be empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTempConfig(t, fmt.Sprintf(base, tc.typ, tc.body)))
			if err == nil {
				t.Fatalf("expected load error containing %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestLoadPluralTargetIDLengthLimit(t *testing.T) {
	// A check_id of 56+ chars cannot carry the 9-char derived suffix within
	// the 64-char id limit; 55 chars is exactly the maximum.
	long := strings.Repeat("a", 56)
	_, err := Load(writeTempConfig(t, `
[agent]
host_name = "test-host"

[[checks]]
check_id = "`+long+`"
type = "http"
urls = ["https://example.com"]
`))
	if err == nil {
		t.Fatal("expected load error for over-long check_id with plural list")
	}
	if !strings.Contains(err.Error(), "too long for plural target lists") {
		t.Errorf("unexpected error: %v", err)
	}

	maxOK := strings.Repeat("a", 55)
	cfg, err := Load(writeTempConfig(t, `
[agent]
host_name = "test-host"

[[checks]]
check_id = "`+maxOK+`"
type = "http"
urls = ["https://example.com"]
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Checks) != 1 || len(cfg.Checks[0].CheckID) != 64 {
		t.Fatalf("expected one 64-char derived id, got %+v", cfg.Checks)
	}
	if err := Validate(cfg); err != nil {
		t.Errorf("max-length derived id rejected: %v", err)
	}
}

func TestValidateDetectsDerivedIDCollision(t *testing.T) {
	target := "https://example.com"
	derived := derivedIDForTest("web", target)
	cfg, err := Load(writeTempConfig(t, `
[agent]
host_name = "test-host"

[[checks]]
check_id = "web"
type = "http"
urls = ["`+target+`"]

[[checks]]
check_id = "`+derived+`"
type = "http"
url = "https://example.org"
`))
	if err != nil {
		t.Fatal(err)
	}
	err = Validate(cfg)
	if err == nil {
		t.Fatal("expected duplicate check_id error")
	}
	if !strings.Contains(err.Error(), "duplicate check_id '"+derived+"'") {
		t.Errorf("unexpected error: %v", err)
	}
}
