package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Gevatter-Tod/vshm/internal/config"
)

// addCheckFlags carries the non-interactive flags of `vshm add-check`.
type addCheckFlags struct {
	configPath     string
	typ            string
	id             string
	target         string
	targets        string
	url            string
	urls           string
	host           string
	hosts          string
	port           int
	socket         string
	database       string
	tlsCA          string
	query          string
	credentialFile string
	secretFile     string
	expectedStatus int
	contains       string
	depth          int
	interval       string
	timeout        string
	set            map[string]bool
}

// AddCheck implements `vshm add-check`: appends a new [[checks]] entry to the
// configuration, interactively prompting for any value not given as a flag.
func AddCheck(ctx context.Context, args []string) error {
	return AddCheckIO(ctx, args, os.Stdin, os.Stdout)
}

// AddCheckIO is AddCheck with explicit input/output streams (used by tests).
func AddCheckIO(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	f := &addCheckFlags{set: map[string]bool{}}
	fs := flag.NewFlagSet("add-check", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.StringVar(&f.configPath, "config", "", "config file path (default "+config.GetConfigPath()+")")
	fs.StringVar(&f.typ, "type", "", "check type: systemd, http, ping, mysql, webdav")
	fs.StringVar(&f.id, "id", "", "check_id ([a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}, unique)")
	fs.StringVar(&f.target, "target", "", "systemd: unit name to monitor")
	fs.StringVar(&f.targets, "targets", "", "systemd: comma-separated unit list (alternative to --target)")
	fs.StringVar(&f.url, "url", "", "http/webdav: URL to check")
	fs.StringVar(&f.urls, "urls", "", "http/webdav: comma-separated URL list (alternative to --url)")
	fs.StringVar(&f.host, "host", "", "ping/mysql: host to check/connect to")
	fs.StringVar(&f.hosts, "hosts", "", "ping/mysql: comma-separated host list (alternative to --host)")
	fs.IntVar(&f.port, "port", 0, "mysql: TCP port (default 3306)")
	fs.StringVar(&f.socket, "socket", "", "mysql: local Unix socket (alternative to host/port/tls-ca)")
	fs.StringVar(&f.database, "database", "", "mysql: database to check")
	fs.StringVar(&f.tlsCA, "tls-ca", "", "mysql: TLS CA certificate path (required for TCP)")
	fs.StringVar(&f.query, "query", "", "mysql: single read-only SELECT query")
	fs.StringVar(&f.credentialFile, "credential-file", "", "credential file path (referenced only, never created)")
	fs.StringVar(&f.secretFile, "secret-file", "", "secret file path (referenced only, never created)")
	fs.IntVar(&f.expectedStatus, "expected-status", 0, "http: expected HTTP status code")
	fs.StringVar(&f.contains, "contains", "", "http: required body substring")
	fs.IntVar(&f.depth, "depth", 0, "webdav: PROPFIND depth, 0 or 1")
	fs.StringVar(&f.interval, "interval", "", "per-check interval override (e.g. 5m, range 1m-7d)")
	fs.StringVar(&f.timeout, "timeout", "", "per-check timeout override (e.g. 10s, range 1s-300s)")
	fs.Usage = func() {
		fmt.Fprintf(out, "usage: vshm add-check [flags] [config]\n\nAppends a new [[checks]] entry to the config (interactive when flags are missing).\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	fs.Visit(func(fl *flag.Flag) { f.set[fl.Name] = true })

	configPath := f.configPath
	if rest := fs.Args(); len(rest) > 0 {
		if len(rest) > 1 {
			return errors.New("usage: vshm add-check [flags] [config]")
		}
		if configPath == "" {
			configPath = rest[0]
		}
	}
	if configPath == "" {
		configPath = config.GetConfigPath()
	}

	// Load with plural expansion so the uniqueness check also catches
	// collisions with derived ids ("<check_id>-<hash>") of plural entries.
	cfg, err := config.Load(configPath)
	if err != nil {
		return withPrivilegeHint(configPath, err)
	}

	p := &prompter{r: bufio.NewReader(in), out: out}

	check, err := resolveCheck(ctx, f, cfg, p)
	if err != nil {
		return err
	}

	err = config.MutateFile(configPath, func(_ *config.Config, oldData []byte) ([]byte, error) {
		return config.AppendCheckBlock(oldData, check), nil
	})
	if err != nil {
		return err
	}

	fmt.Fprintf(out, "Added check %q (type %s) to %s\n", check.CheckID, check.Type, configPath)
	printMutationReminders(out, configPath, check.CredentialFile, check.SecretFile)
	return nil
}

// resolveCheck builds the new CheckConfig from flags, prompting for anything
// missing. Flag-provided values are validated strictly (error, no re-prompt);
// prompted values are re-asked until valid.
func resolveCheck(ctx context.Context, f *addCheckFlags, cfg *config.Config, p *prompter) (config.CheckConfig, error) {
	var check config.CheckConfig

	typ, err := resolveCheckType(f, p)
	if err != nil {
		return check, err
	}
	check.Type = typ

	id, err := resolveCheckID(f, cfg, p)
	if err != nil {
		return check, err
	}
	check.CheckID = id

	get := func(flagVal string, flagName, label string, required bool) (string, error) {
		if f.set[flagName] {
			if required && flagVal == "" {
				return "", fmt.Errorf("--%s is required for %s checks", flagName, typ)
			}
			return flagVal, nil
		}
		if required {
			return p.askRequired(label)
		}
		return p.ask(label, "")
	}
	getList := func(flagVal string, flagName, label string) ([]string, error) {
		if f.set[flagName] {
			return splitList(flagVal)
		}
		s, err := p.ask(label, "")
		if err != nil {
			return nil, err
		}
		return splitList(s)
	}
	getInt := func(flagVal int, flagName, label string, required bool, validate func(int) bool) (int, error) {
		if f.set[flagName] {
			if required && !validate(flagVal) {
				return 0, fmt.Errorf("invalid --%s %d", flagName, flagVal)
			}
			return flagVal, nil
		}
		for {
			s, err := p.ask(label, "")
			if err != nil {
				return 0, err
			}
			if s == "" {
				if required && !p.eof {
					fmt.Fprintln(p.out, "value is required")
					continue
				}
				if required {
					return 0, fmt.Errorf("unexpected end of input")
				}
				return 0, nil
			}
			n, err := strconv.Atoi(s)
			if err != nil || !validate(n) {
				if p.eof {
					return 0, fmt.Errorf("unexpected end of input")
				}
				fmt.Fprintf(p.out, "invalid number %q\n", s)
				continue
			}
			return n, nil
		}
	}

	// targetKeys holds the singular/plural target flag names valid for the
	// chosen type, used for the mutual-exclusion check below.
	var singularFlag, pluralFlag string
	switch typ {
	case "systemd":
		singularFlag, pluralFlag = "target", "targets"
	case "http", "webdav":
		singularFlag, pluralFlag = "url", "urls"
	case "ping":
		singularFlag, pluralFlag = "host", "hosts"
	case "mysql":
		singularFlag, pluralFlag = "host", "hosts"
	}
	if singularFlag != "" && f.set[singularFlag] && f.set[pluralFlag] {
		return check, fmt.Errorf("--%s and --%s are mutually exclusive", singularFlag, pluralFlag)
	}

	switch typ {
	case "systemd":
		if check.Targets, err = getList(f.targets, "targets", "comma-separated unit list (empty = single --target)"); err != nil {
			return check, err
		}
		if len(check.Targets) == 0 {
			if check.Target, err = get(f.target, "target", "systemd target unit (e.g. multi-user.target)", true); err != nil {
				return check, err
			}
		}
	case "http":
		if check.URLs, err = getList(f.urls, "urls", "comma-separated URL list (empty = single --url)"); err != nil {
			return check, err
		}
		if len(check.URLs) == 0 {
			if check.URL, err = get(f.url, "url", "URL to check", true); err != nil {
				return check, err
			}
		}
		if check.ExpectedStatus, err = getInt(f.expectedStatus, "expected-status", "expected HTTP status (empty = autodiscover from the live endpoint)", false, func(n int) bool { return n == 0 || (n >= 100 && n <= 599) }); err != nil {
			return check, err
		}
		if check.BodyContains, err = get(f.contains, "contains", "required body substring (optional)", false); err != nil {
			return check, err
		}
		if check.CredentialFile, err = get(f.credentialFile, "credential-file", "credential file path (optional, referenced only)", false); err != nil {
			return check, err
		}
	case "ping":
		if check.Hosts, err = getList(f.hosts, "hosts", "comma-separated host list (empty = single --host)"); err != nil {
			return check, err
		}
		if len(check.Hosts) == 0 {
			if check.Host, err = get(f.host, "host", "host to ping", true); err != nil {
				return check, err
			}
		}
	case "mysql":
		if check.Query, err = get(f.query, "query", "single read-only SELECT query", true); err != nil {
			return check, err
		}
		if check.CredentialFile, err = get(f.credentialFile, "credential-file", "credential file path", true); err != nil {
			return check, err
		}
		socket, err := get(f.socket, "socket", "Unix socket path (empty = TCP)", false)
		if err != nil {
			return check, err
		}
		if socket != "" {
			if f.set["host"] || f.set["hosts"] || f.set["port"] || f.set["tls-ca"] {
				return check, errors.New("--socket is mutually exclusive with --host/--hosts/--port/--tls-ca")
			}
			check.Socket = socket
		} else {
			if check.Hosts, err = getList(f.hosts, "hosts", "comma-separated host list (empty = single --host)"); err != nil {
				return check, err
			}
			if len(check.Hosts) == 0 {
				if check.Host, err = get(f.host, "host", "MySQL host", true); err != nil {
					return check, err
				}
			}
			if check.TLSCA, err = get(f.tlsCA, "tls-ca", "TLS CA certificate path (required for TCP)", true); err != nil {
				return check, err
			}
			if check.Port, err = getInt(f.port, "port", "port (empty = 3306)", false, func(n int) bool { return n == 0 || (n >= 1 && n <= 65535) }); err != nil {
				return check, err
			}
			if check.Database, err = get(f.database, "database", "database (optional)", false); err != nil {
				return check, err
			}
		}
	case "webdav":
		if check.URLs, err = getList(f.urls, "urls", "comma-separated URL list (empty = single --url)"); err != nil {
			return check, err
		}
		if len(check.URLs) == 0 {
			if check.URL, err = get(f.url, "url", "WebDAV URL to check", true); err != nil {
				return check, err
			}
		}
		if check.Depth, err = getInt(f.depth, "depth", "PROPFIND depth (0 or 1)", true, func(n int) bool { return n == 0 || n == 1 }); err != nil {
			return check, err
		}
		if check.CredentialFile, err = get(f.credentialFile, "credential-file", "credential file path (optional, HTTPS only, referenced only)", false); err != nil {
			return check, err
		}
	default:
		return check, fmt.Errorf("unsupported check type %q", typ)
	}

	if check.SecretFile, err = get(f.secretFile, "secret-file", "secret file path (optional, referenced only)", false); err != nil {
		return check, err
	}
	if check.Interval, err = resolveDuration(f.interval, f.set["interval"], "interval override (optional, e.g. 5m, range 1m-7d)", p, time.Minute, 7*24*time.Hour); err != nil {
		return check, err
	}
	if check.Timeout, err = resolveDuration(f.timeout, f.set["timeout"], "timeout override (optional, e.g. 10s, range 1s-300s)", p, time.Second, 300*time.Second); err != nil {
		return check, err
	}

	// http check without an explicit expected_status: autodiscover it from the
	// live endpoint (issue #5) so the learned code lands in the .toml config.
	if check.Type == "http" && check.ExpectedStatus == 0 {
		code, err := autodiscoverExpectedStatus(ctx, &check, p)
		if err != nil {
			return check, err
		}
		check.ExpectedStatus = code
	}
	return check, nil
}

// splitList splits a comma-separated flag/prompt value into trimmed items,
// dropping empty entries.
func splitList(s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func resolveCheckType(f *addCheckFlags, p *prompter) (string, error) {
	valid := checkTypeList()
	if f.set["type"] {
		if !isValidType(f.typ) {
			return "", fmt.Errorf("invalid --type %q (valid: %s)", f.typ, valid)
		}
		return f.typ, nil
	}
	for {
		v, err := p.askRequired("check type (" + valid + ")")
		if err != nil {
			return "", err
		}
		if isValidType(v) {
			return v, nil
		}
		if p.eof {
			return "", fmt.Errorf("unexpected end of input")
		}
		fmt.Fprintf(p.out, "invalid type %q (valid: %s)\n", v, valid)
	}
}

func checkTypeList() string {
	types := config.ValidCheckTypes()
	names := make([]string, 0, len(types))
	for _, t := range types {
		names = append(names, string(t))
	}
	return strings.Join(names, ", ")
}

func isValidType(t string) bool {
	for _, valid := range config.ValidCheckTypes() {
		if string(valid) == t {
			return true
		}
	}
	return false
}

func resolveCheckID(f *addCheckFlags, cfg *config.Config, p *prompter) (string, error) {
	if f.set["id"] {
		if !config.IsValidCheckID(f.id) {
			return "", fmt.Errorf("invalid --id %q (must match [a-zA-Z0-9][a-zA-Z0-9_.-]{0,63})", f.id)
		}
		if config.HasCheckID(cfg, f.id) {
			return "", fmt.Errorf("check_id %q already exists (configured: %s)", f.id, strings.Join(config.CheckIDs(cfg), ", "))
		}
		return f.id, nil
	}
	for {
		v, err := p.askRequired("check_id (unique, [a-zA-Z0-9][a-zA-Z0-9_.-]{0,63})")
		if err != nil {
			return "", err
		}
		if !config.IsValidCheckID(v) {
			if p.eof {
				return "", fmt.Errorf("unexpected end of input")
			}
			fmt.Fprintf(p.out, "invalid check_id %q (must match [a-zA-Z0-9][a-zA-Z0-9_.-]{0,63})\n", v)
			continue
		}
		if config.HasCheckID(cfg, v) {
			if p.eof {
				return "", fmt.Errorf("unexpected end of input")
			}
			fmt.Fprintf(p.out, "check_id %q already exists (configured: %s)\n", v, strings.Join(config.CheckIDs(cfg), ", "))
			continue
		}
		return v, nil
	}
}

// resolveDuration validates an optional duration override (flag or prompt).
func resolveDuration(flagVal string, flagSet bool, label string, p *prompter, min, max time.Duration) (string, error) {
	check := func(s string) bool {
		if s == "" {
			return true
		}
		d, err := time.ParseDuration(s)
		return err == nil && d >= min && d <= max
	}
	if flagSet {
		if !check(flagVal) {
			return "", fmt.Errorf("invalid duration %q (range %s-%s)", flagVal, min, max)
		}
		return flagVal, nil
	}
	for {
		s, err := p.ask(label, "")
		if err != nil {
			return "", err
		}
		if check(s) {
			return s, nil
		}
		if p.eof {
			return "", fmt.Errorf("unexpected end of input")
		}
		fmt.Fprintf(p.out, "invalid duration %q (range %s-%s)\n", s, min, max)
	}
}

// prompter reads one trimmed line per question from r and writes prompts to
// out. Once the input is exhausted (eof), optional questions yield their
// default and required questions fail instead of looping forever.
type prompter struct {
	r   *bufio.Reader
	out io.Writer
	eof bool
}

// ask prints label (with [default] when def is non-empty) and reads a line;
// an empty line (or end of input) yields def.
func (p *prompter) ask(label, def string) (string, error) {
	if def != "" {
		fmt.Fprintf(p.out, "%s [%s]: ", label, def)
	} else {
		fmt.Fprintf(p.out, "%s: ", label)
	}
	line, err := p.r.ReadString('\n')
	line = strings.TrimSpace(line)
	if errors.Is(err, io.EOF) {
		p.eof = true
	} else if err != nil {
		return "", err
	}
	if line == "" {
		return def, nil
	}
	return line, nil
}

// askRequired asks until a non-empty value is entered.
func (p *prompter) askRequired(label string) (string, error) {
	for {
		v, err := p.ask(label, "")
		if err != nil {
			return "", err
		}
		if v != "" {
			return v, nil
		}
		if p.eof {
			return "", fmt.Errorf("unexpected end of input")
		}
		fmt.Fprintln(p.out, "value is required")
	}
}

// RemoveCheck implements `vshm remove-check <check_id> [config]`: removes
// exactly the [[checks]] entry with that check_id. For a plural-list entry
// (urls/hosts/targets) the base id as written in the file removes the whole
// entry; derived per-target ids are not removable individually.
func RemoveCheck(ctx context.Context, checkID, configPath string) error {
	return RemoveCheckIO(ctx, checkID, configPath, os.Stdout)
}

// RemoveCheckIO is RemoveCheck with an explicit output stream (used by tests).
func RemoveCheckIO(ctx context.Context, checkID, configPath string, out io.Writer) error {
	if checkID == "" {
		return errors.New("usage: vshm remove-check <check_id> [config]")
	}
	if configPath == "" {
		configPath = config.GetConfigPath()
	}
	// Match against the raw (pre-expansion) ids as written in the file.
	data, err := os.ReadFile(configPath)
	if err != nil {
		return withPrivilegeHint(configPath, fmt.Errorf("failed to read config file: %w", err))
	}
	rawCfg, err := config.Parse(data)
	if err != nil {
		return withPrivilegeHint(configPath, err)
	}
	if !config.HasCheckID(rawCfg, checkID) {
		list := strings.Join(config.CheckIDs(rawCfg), ", ")
		if list == "" {
			list = "none"
		}
		return fmt.Errorf("unknown check ID %q (configured: %s)", checkID, list)
	}

	err = config.MutateFile(configPath, func(_ *config.Config, oldData []byte) ([]byte, error) {
		return config.RemoveCheckBlock(oldData, checkID)
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Removed check %q from %s\n", checkID, configPath)
	printMutationReminders(out, configPath, "", "")
	return nil
}

// printMutationReminders prints the post-mutation reminders: the backup path,
// the restart requirement and (when a secret is referenced) the reminder that
// secrets are only referenced, never created or modified.
func printMutationReminders(out io.Writer, configPath, credentialFile, secretFile string) {
	fmt.Fprintf(out, "Backup of the previous config: %s.bak\n", configPath)
	ref := credentialFile
	if ref == "" {
		ref = secretFile
	}
	if ref != "" {
		fmt.Fprintf(out, "Reminder: create the referenced secret file %s yourself (e.g. under %s, root:vshm 0640) — vshm only references secrets, it never creates or modifies them.\n", ref, config.GetSecretsPath())
	}
	fmt.Fprintln(out, "Config changed — restart the service to apply it: sudo systemctl restart vshm")
}

// withPrivilegeHint annotates permission errors with the sudo requirement.
func withPrivilegeHint(path string, err error) error {
	if errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("%w\nhint: %s is typically root:vshm 0640 — run this command via sudo (e.g. sudo vshm remove-check ...)", err, path)
	}
	return err
}
