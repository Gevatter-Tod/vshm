package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/BurntSushi/toml"
)

// Parse decodes TOML data into a Config with strict unknown-key detection.
// It does NOT expand plural target lists (urls/hosts/targets); use Load for
// the expanded view that validation and runtime consumers see.
func Parse(data []byte) (*Config, error) {
	var cfg Config
	meta, err := toml.Decode(string(data), &cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to parse config file: %w", err)
	}
	if undecoded := meta.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, k := range undecoded {
			keys = append(keys, k.String())
		}
		sort.Strings(keys)
		return nil, fmt.Errorf("unknown keys in config: %s", strings.Join(keys, ", "))
	}
	return &cfg, nil
}

// IsValidCheckID reports whether id matches [a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}.
func IsValidCheckID(id string) bool {
	return isValidCheckID(id)
}

// CheckIDs returns the sorted list of check ids in cfg. When cfg comes from
// Load, plural target lists are already expanded and the ids are the derived
// ones ("<check_id>-<hash>"); when cfg comes from Parse, they are the raw
// ids as written in the file.
func CheckIDs(cfg *Config) []string {
	ids := make([]string, 0, len(cfg.Checks))
	for _, c := range cfg.Checks {
		ids = append(ids, c.CheckID)
	}
	sort.Strings(ids)
	return ids
}

// HasCheckID reports whether a check with the given id is present in cfg.
func HasCheckID(cfg *Config, id string) bool {
	for _, c := range cfg.Checks {
		if c.CheckID == id {
			return true
		}
	}
	return false
}

// MutateFile loads the config at path, lets fn produce the new file content
// from the parsed (raw) config and the original bytes, validates the result
// exactly like `vshm validate-config` (strict parse + plural-target expansion
// + Validate) and only then atomically replaces the file. On any error —
// unreadable/unparseable original, fn failure, invalid result — it aborts
// without writing. A successful write keeps a backup of the previous content
// at "<path>.bak" and preserves the file's mode and ownership.
func MutateFile(path string, fn func(cfg *Config, oldData []byte) ([]byte, error)) error {
	oldData, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("failed to read config file: %w", permissionHint(path, err))
	}
	cfg, err := Parse(oldData)
	if err != nil {
		return err
	}
	newData, err := fn(cfg, oldData)
	if err != nil {
		return err
	}
	newCfg, err := Parse(newData)
	if err != nil {
		return fmt.Errorf("resulting config does not parse, aborting without writing: %w", err)
	}
	if err := expandCheckTargets(newCfg); err != nil {
		return fmt.Errorf("resulting config is invalid, aborting without writing: %w", err)
	}
	if err := Validate(newCfg); err != nil {
		return fmt.Errorf("resulting config is invalid, aborting without writing: %w", err)
	}
	return writeFileAtomic(path, oldData, newData)
}

// permissionHint annotates permission errors with the privilege requirement:
// the config lives in /etc/vshm and is root-owned, so mutations usually need
// sudo.
func permissionHint(path string, err error) error {
	if errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("%w\nhint: %s is typically root:vshm 0640 — run this command via sudo (e.g. sudo vshm add-check ...)", err, path)
	}
	return err
}

// writeFileAtomic writes newData to path via temp file + rename, keeping a
// backup of oldData at "<path>.bak". Mode and ownership of the original file
// are preserved on both the new file and the backup.
func writeFileAtomic(path string, oldData, newData []byte) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("failed to stat config file: %w", permissionHint(path, err))
	}
	mode := info.Mode().Perm()
	uid, gid := -1, -1
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		uid, gid = int(st.Uid), int(st.Gid)
	}

	bakPath := path + ".bak"
	if err := writeFileWithMeta(bakPath, oldData, mode, uid, gid); err != nil {
		return fmt.Errorf("failed to write backup %s, aborting without touching %s: %w", bakPath, path, err)
	}

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".vshm.toml.*.tmp")
	if err != nil {
		return fmt.Errorf("failed to create temp file in %s: %w", dir, permissionHint(path, err))
	}
	tmpName := tmp.Name()
	if err := writeFileWithMeta(tmpName, newData, mode, uid, gid); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("failed to write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("failed to sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("failed to close temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("failed to replace %s: %w", path, permissionHint(path, err))
	}
	return nil
}

// writeFileWithMeta writes data to path and applies the given mode and, when
// possible, ownership. Chown failures due to missing privileges are ignored
// (the invoking user owns the file in that case); the mode is always applied.
func writeFileWithMeta(path string, data []byte, mode os.FileMode, uid, gid int) error {
	if err := os.WriteFile(path, data, mode); err != nil {
		return err
	}
	if err := os.Chmod(path, mode); err != nil {
		return err
	}
	if uid >= 0 {
		if err := os.Chown(path, uid, gid); err != nil && !errors.Is(err, os.ErrPermission) {
			return err
		}
	}
	return nil
}

// AppendCheckBlock returns content with a new [[checks]] entry for c appended
// at the end. Only set fields are rendered, in the same order as
// config/example.toml. Singular target keys (url/host/target) are rendered;
// the plural list keys (urls/hosts/targets) are rendered as TOML arrays when
// set.
func AppendCheckBlock(content []byte, c CheckConfig) []byte {
	var b bytes.Buffer
	b.Write(content)
	if len(content) > 0 && !bytes.HasSuffix(content, []byte("\n")) {
		b.WriteByte('\n')
	}
	b.WriteString("\n[[checks]]\n")
	write := func(key, value string) {
		b.WriteString("  " + key + " = " + value + "\n")
	}
	q := func(s string) string { return strconv.Quote(s) }
	list := func(items []string) string {
		parts := make([]string, 0, len(items))
		for _, s := range items {
			parts = append(parts, strconv.Quote(s))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}

	write("check_id", q(c.CheckID))
	write("type", q(c.Type))
	switch c.Type {
	case "systemd":
		if len(c.Targets) > 0 {
			write("targets", list(c.Targets))
		} else {
			write("target", q(c.Target))
		}
	case "http":
		if len(c.URLs) > 0 {
			write("urls", list(c.URLs))
		} else {
			write("url", q(c.URL))
		}
		if c.ExpectedStatus != 0 {
			write("expected_status", strconv.Itoa(c.ExpectedStatus))
		}
		if c.BodyContains != "" {
			write("contains", q(c.BodyContains))
		}
		if c.CredentialFile != "" {
			write("credential_file", q(c.CredentialFile))
		}
	case "ping":
		if len(c.Hosts) > 0 {
			write("hosts", list(c.Hosts))
		} else {
			write("host", q(c.Host))
		}
	case "mysql":
		if c.Socket != "" {
			write("socket", q(c.Socket))
		} else if len(c.Hosts) > 0 {
			write("hosts", list(c.Hosts))
		} else {
			write("host", q(c.Host))
			if c.Port != 0 {
				write("port", strconv.Itoa(c.Port))
			}
			if c.Database != "" {
				write("database", q(c.Database))
			}
			if c.TLSCA != "" {
				write("tls_ca", q(c.TLSCA))
			}
		}
		if c.CredentialFile != "" {
			write("credential_file", q(c.CredentialFile))
		}
		write("query", q(c.Query))
	case "webdav":
		if len(c.URLs) > 0 {
			write("urls", list(c.URLs))
		} else {
			write("url", q(c.URL))
		}
		write("depth", strconv.Itoa(c.Depth))
		if c.CredentialFile != "" {
			write("credential_file", q(c.CredentialFile))
		}
	}
	if c.SecretFile != "" {
		write("secret_file", q(c.SecretFile))
	}
	if c.Interval != "" {
		write("interval", q(c.Interval))
	}
	if c.Timeout != "" {
		write("timeout", q(c.Timeout))
	}
	return b.Bytes()
}

// RemoveCheckBlock returns content with the single [[checks]] block whose
// check_id equals checkID removed; all other entries and all other content are
// left byte-identical. The check_id is matched against the raw (pre-expansion)
// id of the block, i.e. the id as written in the file — for a plural-list
// entry that is the base id, and the whole entry (all its targets) is removed.
// It returns an error when no such block exists.
func RemoveCheckBlock(content []byte, checkID string) ([]byte, error) {
	lines := strings.Split(string(content), "\n")

	type block struct{ start, end int }
	var blocks []block
	inChecks := false
	start := -1
	for i, ln := range lines {
		t := strings.TrimSpace(ln)
		if !strings.HasPrefix(t, "[") {
			continue
		}
		if inChecks {
			blocks = append(blocks, block{start, i})
			inChecks = false
		}
		if strings.HasPrefix(t, "[[checks]]") {
			inChecks = true
			start = i
		}
	}
	if inChecks {
		blocks = append(blocks, block{start, len(lines)})
	}

	for _, b := range blocks {
		var v struct {
			Checks []CheckConfig `toml:"checks"`
		}
		if _, err := toml.Decode(strings.Join(lines[b.start:b.end], "\n"), &v); err != nil {
			continue
		}
		if len(v.Checks) != 1 || v.Checks[0].CheckID != checkID {
			continue
		}
		s, e := b.start, b.end
		if s > 0 && strings.TrimSpace(lines[s-1]) == "" {
			s--
		}
		out := make([]string, 0, len(lines)-(e-s))
		out = append(out, lines[:s]...)
		out = append(out, lines[e:]...)
		return []byte(strings.Join(out, "\n")), nil
	}
	return nil, fmt.Errorf("no [[checks]] entry with check_id %q", checkID)
}
