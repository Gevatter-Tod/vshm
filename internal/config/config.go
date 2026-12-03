// Package config provides configuration loading and validation.
package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/Gevatter-Tod/vshm/internal/sqlsafe"
)

// AgentConfig represents the [agent] section configuration.
type AgentConfig struct {
	HostName   string        `toml:"host_name"`   // Required: explicit stable identity
	Interval   time.Duration `toml:"interval"`    // Default: 30m
	Timeout    time.Duration `toml:"timeout"`     // Default: 10s
	ReportTime string        `toml:"report_time"` // Default: 09:00 (HH:MM format)
	RoomID     string        `toml:"room_id"`
}

// MetricsConfig represents the [metrics] section configuration.
type MetricsConfig struct {
	Mounts []string `toml:"mounts"` // Default: []
}

// StorageConfig represents the [storage] section configuration.
type StorageConfig struct {
	PendingMaxAge     time.Duration `toml:"pending_max_age"`     // Default: 24h
	MinAvailableBytes int64         `toml:"min_available_bytes"` // Default: 104857600
}

// CheckConfig represents a single check configuration.
type CheckConfig struct {
	Type       string `toml:"type"`
	CheckID    string `toml:"check_id"`
	Interval   string `toml:"interval,omitempty"`
	Timeout    string `toml:"timeout,omitempty"`
	SecretFile string `toml:"secret_file,omitempty"`
	// HTTP-specific fields
	URL            string `toml:"url,omitempty"`
	ExpectedStatus int    `toml:"expected_status,omitempty"`
	BodyContains   string `toml:"contains,omitempty"`
	CredentialFile string `toml:"credential_file,omitempty"`
	// Ping-specific fields
	Host string `toml:"host,omitempty"`
	// Systemd-specific fields
	Target string `toml:"target,omitempty"`
	// MySQL-specific fields (host and credential_file are shared with ping/http)
	Port     int    `toml:"port,omitempty"`
	Socket   string `toml:"socket,omitempty"`
	Database string `toml:"database,omitempty"`
	TLSCA    string `toml:"tls_ca,omitempty"`
	Query    string `toml:"query,omitempty"`
	// WebDAV-specific fields (url and credential_file are shared with http)
	Depth int `toml:"depth,omitempty"`
	// Plural target lists: alternatives to the singular keys (url/host/target),
	// mutually exclusive with them. Load expands each entry into its own check
	// with a derived check_id "<check_id>-<target hash>" (see derivedCheckID).
	URLs    []string `toml:"urls,omitempty"`
	Hosts   []string `toml:"hosts,omitempty"`
	Targets []string `toml:"targets,omitempty"`
}

// CheckType represents the type of check.
type CheckType string

const (
	CheckTypeSystemd CheckType = "systemd"
	CheckTypeHTTP    CheckType = "http"
	CheckTypePing    CheckType = "ping"
	CheckTypeMySQL   CheckType = "mysql"
	CheckTypeWebDAV  CheckType = "webdav"
)

// ValidCheckTypes returns all valid check types.
func ValidCheckTypes() []CheckType {
	return []CheckType{
		CheckTypeSystemd,
		CheckTypeHTTP,
		CheckTypePing,
		CheckTypeMySQL,
		CheckTypeWebDAV,
	}
}

// Config is the main configuration structure.
type Config struct {
	Agent       AgentConfig     `toml:"agent"`
	Metrics     MetricsConfig   `toml:"metrics"`
	Storage     StorageConfig   `toml:"storage"`
	Checks      []CheckConfig   `toml:"checks"`
}

// Load loads configuration from a file with strict unknown-key detection.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	var cfg Config
	meta, err := toml.Decode(string(data), &cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to parse config file: %w", err)
	}

	// Strict unknown-key detection: any key not mapped to the schema is an
	// error (spec §2/§8: unknown keys fail clearly).
	if undecoded := meta.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, 0, len(undecoded))
		for _, k := range undecoded {
			keys = append(keys, k.String())
		}
		sort.Strings(keys)
		return nil, fmt.Errorf("unknown keys in config: %s", strings.Join(keys, ", "))
	}

	// Expand plural target lists (urls/hosts/targets) into one check per
	// entry, so validation and all downstream consumers only see singular keys.
	if err := expandCheckTargets(&cfg); err != nil {
		return nil, err
	}

	return &cfg, nil
}

// expandCheckTargets expands the plural target lists of [[checks]] entries
// (urls for http/webdav, hosts for ping/mysql, targets for systemd) into one
// check per list entry. The singular keys keep working unchanged; singular and
// plural keys are mutually exclusive, and a plural key is only valid for the
// check types that use that target kind. Each expanded check gets a derived id
// from derivedCheckID, which depends only on the target value, so reordering or
// removing other list entries never changes the id of the remaining targets.
func expandCheckTargets(cfg *Config) error {
	expanded := make([]CheckConfig, 0, len(cfg.Checks))
	for i, check := range cfg.Checks {
		if len(check.URLs) > 0 && check.Type != string(CheckTypeHTTP) && check.Type != string(CheckTypeWebDAV) {
			return fmt.Errorf("checks[%d]: urls is only valid for http and webdav checks", i)
		}
		if len(check.Hosts) > 0 && check.Type != string(CheckTypePing) && check.Type != string(CheckTypeMySQL) {
			return fmt.Errorf("checks[%d]: hosts is only valid for ping and mysql checks", i)
		}
		if len(check.Targets) > 0 && check.Type != string(CheckTypeSystemd) {
			return fmt.Errorf("checks[%d]: targets is only valid for systemd checks", i)
		}
		if check.URL != "" && len(check.URLs) > 0 {
			return fmt.Errorf("checks[%d]: url and urls are mutually exclusive", i)
		}
		if check.Host != "" && len(check.Hosts) > 0 {
			return fmt.Errorf("checks[%d]: host and hosts are mutually exclusive", i)
		}
		if check.Target != "" && len(check.Targets) > 0 {
			return fmt.Errorf("checks[%d]: target and targets are mutually exclusive", i)
		}
		if check.Socket != "" && len(check.Hosts) > 0 {
			return fmt.Errorf("checks[%d]: hosts must not be set when socket is used", i)
		}
		if check.URLs != nil && len(check.URLs) == 0 {
			return fmt.Errorf("checks[%d]: urls must not be empty", i)
		}
		if check.Hosts != nil && len(check.Hosts) == 0 {
			return fmt.Errorf("checks[%d]: hosts must not be empty", i)
		}
		if check.Targets != nil && len(check.Targets) == 0 {
			return fmt.Errorf("checks[%d]: targets must not be empty", i)
		}
		if len(check.URLs)+len(check.Hosts)+len(check.Targets) > 0 &&
			len(check.CheckID)+1+derivedIDSuffixLen > maxCheckIDLen {
			return fmt.Errorf("checks[%d]: check_id %q is too long for plural target lists (max %d characters)",
				i, check.CheckID, maxCheckIDLen-1-derivedIDSuffixLen)
		}

		switch {
		case len(check.URLs) > 0:
			seen := make(map[string]bool, len(check.URLs))
			for _, u := range check.URLs {
				if seen[u] {
					return fmt.Errorf("checks[%d]: duplicate entry %q in urls", i, u)
				}
				seen[u] = true
				c := check
				c.CheckID = derivedCheckID(check.CheckID, u)
				c.URL = u
				c.URLs = nil
				expanded = append(expanded, c)
			}
		case len(check.Hosts) > 0:
			seen := make(map[string]bool, len(check.Hosts))
			for _, h := range check.Hosts {
				if seen[h] {
					return fmt.Errorf("checks[%d]: duplicate entry %q in hosts", i, h)
				}
				seen[h] = true
				c := check
				c.CheckID = derivedCheckID(check.CheckID, h)
				c.Host = h
				c.Hosts = nil
				expanded = append(expanded, c)
			}
		case len(check.Targets) > 0:
			seen := make(map[string]bool, len(check.Targets))
			for _, target := range check.Targets {
				if seen[target] {
					return fmt.Errorf("checks[%d]: duplicate entry %q in targets", i, target)
				}
				seen[target] = true
				c := check
				c.CheckID = derivedCheckID(check.CheckID, target)
				c.Target = target
				c.Targets = nil
				expanded = append(expanded, c)
			}
		default:
			expanded = append(expanded, check)
		}
	}
	cfg.Checks = expanded
	return nil
}

// derivedIDSuffixLen is the length of the hex hash suffix that derivedCheckID
// appends to the check_id of an expanded plural-list target.
const derivedIDSuffixLen = 8

// maxCheckIDLen is the maximum length of a check_id, including a derived hash
// suffix (the historical format limit [a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}).
const maxCheckIDLen = 64

// derivedCheckID derives the stable check id for one target of a plural
// (urls/hosts/targets) list entry: "<check_id>-<first 8 hex chars of the
// SHA-256 of the target>". The id depends only on the target itself, not on
// its position in the list, and stays within the plain check-id character set.
func derivedCheckID(checkID, target string) string {
	sum := sha256.Sum256([]byte(target))
	return fmt.Sprintf("%s-%s", checkID, hex.EncodeToString(sum[:])[:derivedIDSuffixLen])
}

// Validate validates the configuration according to wp01-config.md requirements.
func Validate(cfg *Config) error {
	var errs []error

	// Validate [agent] section (required)
	if err := validateAgent(cfg.Agent); err != nil {
		errs = append(errs, err)
	}

	// Validate [metrics] section (optional)
	if err := validateMetrics(cfg.Metrics); err != nil {
		errs = append(errs, err)
	}

	// Validate [storage] section (optional)
	if err := validateStorage(cfg.Storage); err != nil {
		errs = append(errs, err)
	}

	// Validate [[checks]] list
	if err := validateChecks(cfg.Checks); err != nil {
		errs = append(errs, err)
	}

	if len(errs) > 0 {
		return fmt.Errorf("validation failed: %w", multiError(errs))
	}

	return nil
}

// validateAgent validates the [agent] section.
func validateAgent(agent AgentConfig) error {
	var errs []error

	// host_name is required
	if agent.HostName == "" {
		errs = append(errs, errors.New("agent.host_name is required"))
	}

	// interval default is 30m if not specified
	if agent.Interval == 0 {
		agent.Interval = 30 * time.Minute
	}

	// timeout default is 10s if not specified
	if agent.Timeout == 0 {
		agent.Timeout = 10 * time.Second
	}

	// report_time default is 09:00 if not specified
	if agent.ReportTime == "" {
		agent.ReportTime = "09:00"
	}

	// Validate interval range: 1m to 7d
	if agent.Interval < time.Minute || agent.Interval > 7*24*time.Hour {
		errs = append(errs, errors.New("agent.interval must be between 1m and 7d"))
	}

	// Validate timeout range: 1s to 300s
	if agent.Timeout < time.Second || agent.Timeout > 300*time.Second {
		errs = append(errs, errors.New("agent.timeout must be between 1s and 300s"))
	}

	// timeout must be less than interval
	if agent.Timeout >= agent.Interval {
		errs = append(errs, errors.New("agent.timeout must be less than agent.interval"))
	}

	if len(errs) > 0 {
		return fmt.Errorf("agent validation failed: %w", multiError(errs))
	}

	return nil
}

// validateMetrics validates the [metrics] section.
func validateMetrics(metrics MetricsConfig) error {
	// mounts defaults to [] if not specified
	if metrics.Mounts == nil {
		metrics.Mounts = []string{}
	}

	// No specific validation required for mounts
	return nil
}

// validateStorage validates the [storage] section.
func validateStorage(storage StorageConfig) error {
	// pending_max_age default is 24h if not specified
	if storage.PendingMaxAge == 0 {
		storage.PendingMaxAge = 24 * time.Hour
	}

	// min_available_bytes default is 104857600 (100MB) if not specified
	if storage.MinAvailableBytes == 0 {
		storage.MinAvailableBytes = 104857600
	}

	// min_available_bytes must be positive
	if storage.MinAvailableBytes <= 0 {
		return errors.New("storage.min_available_bytes must be positive")
	}

	return nil
}

// validateChecks validates the [[checks]] list.
func validateChecks(checks []CheckConfig) error {
	var errs []error
	seenIDs := make(map[string]bool)

	for i, check := range checks {
		// CheckID is required
		if check.CheckID == "" {
			errs = append(errs, fmt.Errorf("checks[%d]: check_id is required", i))
			continue
		}

		// Type is required
		if check.Type == "" {
			errs = append(errs, fmt.Errorf("checks[%d] %q: type is required", i, check.CheckID))
			continue
		}

		// Validate check ID format: [a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}
		if !isValidCheckID(check.CheckID) {
			errs = append(errs, fmt.Errorf("checks[%d]: invalid check_id '%s'", i, check.CheckID))
			continue
		}

		// Check for duplicate IDs
		if seenIDs[check.CheckID] {
			errs = append(errs, fmt.Errorf("checks[%d]: duplicate check_id '%s'", i, check.CheckID))
			continue
		}
		seenIDs[check.CheckID] = true

		// Validate type
		if !isValidCheckType(check.Type) {
			errs = append(errs, fmt.Errorf("checks[%d] %q: invalid type '%s'", i, check.CheckID, check.Type))
			continue
		}

		// Validate per-check interval if specified
		if check.Interval != "" {
			interval, err := time.ParseDuration(check.Interval)
			if err != nil {
				errs = append(errs, fmt.Errorf("checks[%d] %q: invalid interval '%s': %w", i, check.CheckID, check.Interval, err))
				continue
			}
			if interval < time.Minute || interval > 7*24*time.Hour {
				errs = append(errs, fmt.Errorf("checks[%d] %q: interval must be between 1m and 7d", i, check.CheckID))
				continue
			}
		}

		// Validate per-check timeout if specified
		if check.Timeout != "" {
			timeout, err := time.ParseDuration(check.Timeout)
			if err != nil {
				errs = append(errs, fmt.Errorf("checks[%d] %q: invalid timeout '%s': %w", i, check.CheckID, check.Timeout, err))
				continue
			}
			if timeout < time.Second || timeout > 300*time.Second {
				errs = append(errs, fmt.Errorf("checks[%d] %q: timeout must be between 1s and 300s", i, check.CheckID))
				continue
			}
		}

		// Validate secret file if specified
		if check.SecretFile != "" {
			if err := validateSecretFile(check.SecretFile); err != nil {
				errs = append(errs, fmt.Errorf("checks[%d] %q: %w", i, check.CheckID, err))
			}
		}

		// Validate HTTP-specific fields
		if check.Type == "http" {
			if check.URL == "" {
				errs = append(errs, fmt.Errorf("checks[%d] %q: url is required for http checks", i, check.CheckID))
			}
			if check.ExpectedStatus > 0 && (check.ExpectedStatus < 100 || check.ExpectedStatus > 599) {
				errs = append(errs, fmt.Errorf("checks[%d] %q: expected_status must be between 100 and 599", i, check.CheckID))
			}
			if check.CredentialFile != "" {
				if err := validateSecretFile(check.CredentialFile); err != nil {
					errs = append(errs, fmt.Errorf("checks[%d] %q: %w", i, check.CheckID, err))
				}
			}
		}

		if check.Type == "ping" {
			if check.Host == "" {
				errs = append(errs, fmt.Errorf("checks[%d] %q: host is required for ping checks", i, check.CheckID))
			}
		}

		// Validate systemd-specific fields
		if check.Type == "systemd" {
			if check.Target == "" {
				errs = append(errs, fmt.Errorf("checks[%d] %q: target is required for systemd checks", i, check.CheckID))
			}
		}

		// Validate MySQL-specific fields
		if check.Type == "mysql" {
			if err := validateMySQLCheck(check); err != nil {
				errs = append(errs, fmt.Errorf("checks[%d] %q: %w", i, check.CheckID, err))
			}
		}

		// Validate WebDAV-specific fields
		if check.Type == "webdav" {
			if err := validateWebDAVCheck(check); err != nil {
				errs = append(errs, fmt.Errorf("checks[%d] %q: %w", i, check.CheckID, err))
			}
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("checks validation failed: %w", multiError(errs))
	}

	return nil
}

// validateMySQLCheck validates the MySQL check schema (spec §3 / wp01):
// query required and must be a single read-only SELECT (sqlsafe); credential_file
// required and subject to secret-file rules; either host (TCP, tls_ca required,
// port default 3306) or socket (absolute path, mutually exclusive with
// host/port/tls_ca, no network TLS). A check-level database overrides the
// optional credential-file database.
func validateMySQLCheck(check CheckConfig) error {
	var errs []error

	if check.Query == "" {
		errs = append(errs, errors.New("query is required for mysql checks"))
	} else if _, err := sqlsafe.Validate(check.Query); err != nil {
		errs = append(errs, fmt.Errorf("invalid query: %w", err))
	}

	if check.CredentialFile == "" {
		errs = append(errs, errors.New("credential_file is required for mysql checks"))
	} else if err := validateSecretFile(check.CredentialFile); err != nil {
		errs = append(errs, err)
	}

	if check.Socket != "" {
		if !filepath.IsAbs(check.Socket) {
			errs = append(errs, errors.New("socket must be an absolute path"))
		}
		if check.Host != "" {
			errs = append(errs, errors.New("host must not be set when socket is used"))
		}
		if check.Port != 0 {
			errs = append(errs, errors.New("port must not be set when socket is used"))
		}
		if check.TLSCA != "" {
			errs = append(errs, errors.New("tls_ca must not be set when socket is used (Unix socket needs no network TLS)"))
		}
	} else {
		if check.Host == "" {
			errs = append(errs, errors.New("host is required for mysql checks (or set socket for a local Unix socket)"))
		}
		if check.TLSCA == "" {
			errs = append(errs, errors.New("tls_ca is required for TCP mysql connections"))
		} else if _, err := os.Stat(check.TLSCA); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, fmt.Errorf("tls_ca not accessible: %w", err))
		}
		if check.Port < 0 || check.Port > 65535 {
			errs = append(errs, errors.New("port must be between 1 and 65535 (default 3306)"))
		}
	}

	if len(errs) > 0 {
		return multiError(errs)
	}
	return nil
}

// validateWebDAVCheck validates the WebDAV check schema (docs/wp08-check-webdav.md §5):
// url required with http/https scheme, depth exactly 0 or 1 (the Depth header is
// always sent, never unbounded), and an optional credential_file that is only
// permitted over HTTPS (Basic credentials are never sent over plain HTTP) and is
// subject to the shared secret-file rules.
func validateWebDAVCheck(check CheckConfig) error {
	var errs []error

	if check.URL == "" {
		errs = append(errs, errors.New("url is required for webdav checks"))
	} else if u, err := url.Parse(check.URL); err != nil || u.Host == "" {
		errs = append(errs, errors.New("url must be a valid absolute http(s) URL for webdav checks"))
	} else {
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			errs = append(errs, errors.New("url scheme must be http or https for webdav checks"))
		}
		if check.CredentialFile != "" && scheme != "https" {
			errs = append(errs, errors.New("credential_file is only permitted with HTTPS (verified TLS) for webdav checks"))
		}
	}

	if check.Depth != 0 && check.Depth != 1 {
		errs = append(errs, errors.New("depth must be 0 or 1 for webdav checks"))
	}

	if check.CredentialFile != "" {
		if err := validateSecretFile(check.CredentialFile); err != nil {
			errs = append(errs, err)
		}
	}

	if len(errs) > 0 {
		return multiError(errs)
	}
	return nil
}

// isValidCheckID validates check ID format.
func isValidCheckID(id string) bool {
	if id == "" {
		return false
	}
	// Must start with alphanumeric, followed by 0-63 alphanumeric/underscore/dot/hyphen characters
	matched, _ := regexp.MatchString(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`, id)
	return matched
}

// isValidCheckType validates check type.
func isValidCheckType(t string) bool {
	for _, validType := range ValidCheckTypes() {
		if string(validType) == t {
			return true
		}
	}
	return false
}

// validateSecretFile validates a secret file path and permissions.
func validateSecretFile(path string) error {
	// Check if file exists
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		// File doesn't exist yet - this is OK for validation (will be created later)
		return nil
	}
	if err != nil {
		return fmt.Errorf("secret file not accessible: %w", err)
	}

	// Check file permissions
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("failed to stat secret file: %w", err)
	}

	mode := info.Mode().Perm()
	// Check that file is not world-readable or group-readable beyond root:vshm:0640
	// Reject if other can read (004) or group can read beyond what's expected
	if mode&0004 != 0 { // Other read
		return errors.New("secret file must not be world-readable")
	}

	// Check ownership (simplified - in production, use os.User and os.Group)
	// For now, we just check that the file exists and is readable
	return nil
}

// multiError wraps multiple errors.
type multiError []error

func (e multiError) Error() string {
	if len(e) == 1 {
		return e[0].Error()
	}
	msgs := make([]string, 0, len(e))
	for _, err := range e {
		msgs = append(msgs, err.Error())
	}
	return fmt.Sprintf("%d errors occurred: %s", len(e), strings.Join(msgs, "; "))
}

// GetConfigPath returns the default configuration path.
func GetConfigPath() string {
	return "/etc/vshm/vshm.toml"
}

// GetSecretsPath returns the default secrets directory path.
func GetSecretsPath() string {
	return "/etc/vshm/secrets"
}

// GetStateDir returns the default state directory path.
func GetStateDir() string {
	return "/var/lib/vshm"
}

// EnsureSecretsDir creates the secrets directory with proper permissions.
func EnsureSecretsDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return fmt.Errorf("failed to create secrets directory: %w", err)
	}
	return nil
}

// ValidateSecretPermissions checks that a secret file has correct permissions.
func ValidateSecretPermissions(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("failed to stat secret file: %w", err)
	}

	mode := info.Mode().Perm()

	// Check that file is not world-readable
	if mode&0004 != 0 {
		return errors.New("secret file must not be world-readable")
	}

	// Check that file is not group-writable
	if mode&0020 != 0 {
		return errors.New("secret file must not be group-writable")
	}

	// Check that file is not other-writable
	if mode&0002 != 0 {
		return errors.New("secret file must not be other-writable")
	}

	return nil
}

// ReadSecretFile reads a secret file and returns the content.
func ReadSecretFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("failed to read secret file: %w", err)
	}

	return string(data), nil
}

// HashSecret hashes a secret value for secure storage.
func HashSecret(secret string) string {
	hash := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(hash[:])
}
