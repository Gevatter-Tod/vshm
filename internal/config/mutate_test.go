package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const mutateBaseConfig = `# comment that must survive mutations
[agent]
host_name = "test-host"
interval = "1m"
timeout = "10s"

[[checks]]
check_id = "first"
type = "ping"
host = "192.0.2.1"

[[checks]]
check_id = "second"
type = "systemd"
target = "multi-user.target"
`

func writeMutateConfig(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vshm.toml")
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMutateFileAppendsCheckAtomically(t *testing.T) {
	path := writeMutateConfig(t, mutateBaseConfig, 0o640)
	added := CheckConfig{CheckID: "new-http", Type: "http", URL: "https://example.org/health", ExpectedStatus: 200, Interval: "1m"}

	err := MutateFile(path, func(cfg *Config, oldData []byte) ([]byte, error) {
		if !HasCheckID(cfg, "first") || !HasCheckID(cfg, "second") {
			t.Fatalf("expected existing checks visible in fn, got %v", CheckIDs(cfg))
		}
		return AppendCheckBlock(oldData, added), nil
	})
	if err != nil {
		t.Fatalf("MutateFile: %v", err)
	}

	newData, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("mutated file must load: %v", err)
	}
	if !HasCheckID(cfg, "new-http") || len(cfg.Checks) != 3 {
		t.Fatalf("want 3 checks incl. new-http, got %v", CheckIDs(cfg))
	}
	if !strings.Contains(string(newData), "# comment that must survive mutations") {
		t.Error("unrelated comments must be preserved")
	}
	if !strings.Contains(string(newData), `check_id = "new-http"`) {
		t.Error("appended block missing check_id")
	}

	bak, err := os.ReadFile(path + ".bak")
	if err != nil {
		t.Fatalf("backup must exist: %v", err)
	}
	if string(bak) != mutateBaseConfig {
		t.Error("backup must contain the previous content")
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Errorf("mode not preserved: %o", info.Mode().Perm())
	}
	bakInfo, err := os.Stat(path + ".bak")
	if err != nil {
		t.Fatal(err)
	}
	if bakInfo.Mode().Perm() != 0o640 {
		t.Errorf("backup mode not preserved: %o", bakInfo.Mode().Perm())
	}
}

func TestMutateFileAbortsWithoutWritingWhenResultInvalid(t *testing.T) {
	path := writeMutateConfig(t, mutateBaseConfig, 0o600)

	err := MutateFile(path, func(cfg *Config, oldData []byte) ([]byte, error) {
		dup := CheckConfig{CheckID: "first", Type: "ping", Host: "192.0.2.2"}
		return AppendCheckBlock(oldData, dup), nil
	})
	if err == nil {
		t.Fatal("expected validation failure for duplicate check_id")
	}
	if !strings.Contains(err.Error(), "aborting without writing") {
		t.Errorf("error should state that nothing was written: %v", err)
	}

	data, rerr := os.ReadFile(path)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if string(data) != mutateBaseConfig {
		t.Error("file must be unchanged after aborted mutation")
	}
	if _, serr := os.Stat(path + ".bak"); !os.IsNotExist(serr) {
		t.Error("no backup must be written when the mutation aborts")
	}
}

func TestMutateFileAbortsWhenFnFails(t *testing.T) {
	path := writeMutateConfig(t, mutateBaseConfig, 0o600)
	err := MutateFile(path, func(cfg *Config, oldData []byte) ([]byte, error) {
		return nil, os.ErrPermission
	})
	if err == nil {
		t.Fatal("expected fn error to propagate")
	}
	data, _ := os.ReadFile(path)
	if string(data) != mutateBaseConfig {
		t.Error("file must be unchanged when fn fails")
	}
}

func TestRemoveCheckBlockRemovesExactlyOneEntry(t *testing.T) {
	out, err := RemoveCheckBlock([]byte(mutateBaseConfig), "first")
	if err != nil {
		t.Fatalf("RemoveCheckBlock: %v", err)
	}
	cfg, err := Parse(out)
	if err != nil {
		t.Fatalf("result must parse: %v", err)
	}
	if HasCheckID(cfg, "first") {
		t.Error("first must be removed")
	}
	if !HasCheckID(cfg, "second") || len(cfg.Checks) != 1 {
		t.Errorf("only 'second' must remain, got %v", CheckIDs(cfg))
	}
	if !strings.Contains(string(out), "# comment that must survive mutations") {
		t.Error("other content must be untouched")
	}
	if !strings.Contains(string(out), `target = "multi-user.target"`) {
		t.Error("remaining check block must be untouched")
	}

	if _, err := RemoveCheckBlock([]byte(mutateBaseConfig), "nope"); err == nil {
		t.Error("expected error for unknown check_id")
	}
}

func TestMutateFileRemoveCheck(t *testing.T) {
	path := writeMutateConfig(t, mutateBaseConfig, 0o600)
	err := MutateFile(path, func(cfg *Config, oldData []byte) ([]byte, error) {
		return RemoveCheckBlock(oldData, "second")
	})
	if err != nil {
		t.Fatalf("MutateFile: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if HasCheckID(cfg, "second") || !HasCheckID(cfg, "first") || len(cfg.Checks) != 1 {
		t.Fatalf("want only 'first' left, got %v", CheckIDs(cfg))
	}
}

func TestCheckIDHelpers(t *testing.T) {
	valid := []string{"a", "A1", "check_1.x-y", strings.Repeat("a", 64)}
	invalid := []string{"", "-lead", ".lead", "_lead", "has space", "umlaut-ü", strings.Repeat("a", 65)}
	for _, id := range valid {
		if !IsValidCheckID(id) {
			t.Errorf("expected valid: %q", id)
		}
	}
	for _, id := range invalid {
		if IsValidCheckID(id) {
			t.Errorf("expected invalid: %q", id)
		}
	}

	cfg := &Config{Checks: []CheckConfig{{CheckID: "b"}, {CheckID: "a"}}}
	ids := CheckIDs(cfg)
	if len(ids) != 2 || ids[0] != "a" || ids[1] != "b" {
		t.Errorf("CheckIDs must be sorted, got %v", ids)
	}
	if !HasCheckID(cfg, "a") || HasCheckID(cfg, "c") {
		t.Error("HasCheckID mismatch")
	}
}
