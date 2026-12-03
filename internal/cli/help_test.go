package cli

import (
	"strings"
	"testing"
)

// TestUsageListsEveryCommand: the overview must mention every runnable
// command with its one-line description (matching docs/architecture.md and
// docs/operations.md wording).
func TestUsageListsEveryCommand(t *testing.T) {
	usage := Usage()
	wantPhrases := map[string]string{
		"validate-config": "no network, no send",
		"validate-matrix": "non-sending Matrix compatibility check",
		"check":           "no incident mutation, no send, nothing persisted",
		"once":            "one full monitoring pass",
		"status":          "outbox counts+reasons",
		"test-matrix":     "only sending command",
		"run":             "foreground agent",
		"version":         "print the version",
		"help":            "command-specific help",
	}
	for _, name := range Commands() {
		if !strings.Contains(usage, name) {
			t.Errorf("usage overview does not list command %q", name)
		}
	}
	for name, phrase := range wantPhrases {
		if !strings.Contains(usage, phrase) {
			t.Errorf("usage overview for %q lacks description phrase %q", name, phrase)
		}
	}
	if !strings.Contains(usage, "vshm <command> [arguments]") {
		t.Errorf("usage overview lacks the synopsis line")
	}
}

// TestCommandUsageKnownAndUnknown: every listed command has non-empty
// command-specific help starting with its usage line; unknown names fail.
func TestCommandUsageKnownAndUnknown(t *testing.T) {
	for _, name := range Commands() {
		text, ok := CommandUsage(name)
		if !ok {
			t.Errorf("CommandUsage(%q) not ok for a listed command", name)
			continue
		}
		if !strings.HasPrefix(text, "Usage: vshm "+name) {
			t.Errorf("CommandUsage(%q) does not start with its usage line, got %q", name, firstLine(text))
		}
	}
	if _, ok := CommandUsage("bogus"); ok {
		t.Errorf("CommandUsage(\"bogus\") must not be ok")
	}
}

// TestPrintCommandUsage: writes text and reports known/unknown correctly.
func TestPrintCommandUsage(t *testing.T) {
	var b strings.Builder
	if !PrintCommandUsage(&b, "check") {
		t.Fatalf("PrintCommandUsage(check) returned false")
	}
	if !strings.Contains(b.String(), "vshm check [ID] [config]") {
		t.Fatalf("PrintCommandUsage(check) wrote unexpected text: %q", b.String())
	}
	b.Reset()
	if PrintCommandUsage(&b, "nope") {
		t.Fatalf("PrintCommandUsage(nope) returned true")
	}
	if b.Len() != 0 {
		t.Fatalf("PrintCommandUsage(nope) wrote %q for an unknown command", b.String())
	}
}

// TestHelpFlagHelpers: -h/--help are help flags, other dash-args are not.
func TestHelpFlagHelpers(t *testing.T) {
	for _, f := range []string{"-h", "--help"} {
		if !IsHelpFlag(f) {
			t.Errorf("IsHelpFlag(%q) = false, want true", f)
		}
	}
	for _, f := range []string{"-v", "--bogus", "-", "config.toml"} {
		if IsHelpFlag(f) {
			t.Errorf("IsHelpFlag(%q) = true, want false", f)
		}
	}
	if !HasHelpFlag([]string{"/tmp/x", "--help"}) {
		t.Errorf("HasHelpFlag with --help in args = false, want true")
	}
	if HasHelpFlag([]string{"/tmp/x", "y"}) {
		t.Errorf("HasHelpFlag without help flag = true, want false")
	}
	if got := UnknownFlag([]string{"/tmp/x", "--bogus", "-z"}); got != "--bogus" {
		t.Errorf("UnknownFlag = %q, want %q", got, "--bogus")
	}
	if got := UnknownFlag([]string{"/tmp/x", "--help"}); got != "" {
		t.Errorf("UnknownFlag with only a help flag = %q, want \"\"", got)
	}
	if got := UnknownFlag(nil); got != "" {
		t.Errorf("UnknownFlag(nil) = %q, want \"\"", got)
	}
}

// TestCommandHelpBehaviorNotes: the behavior notes required by the issue
// (check does not persist/send, test-matrix is the only sender) appear in
// the per-command help.
func TestCommandHelpBehaviorNotes(t *testing.T) {
	check, _ := CommandUsage("check")
	if !strings.Contains(check, "nothing persisted") || !strings.Contains(check, "no send") {
		t.Errorf("check help lacks the no-persist/no-send note:\n%s", check)
	}
	tm, _ := CommandUsage("test-matrix")
	if !strings.Contains(tm, "only sending command") {
		t.Errorf("test-matrix help lacks the only-sending note:\n%s", tm)
	}
	once, _ := CommandUsage("once")
	if !strings.Contains(once, "incident/outbox pipeline") {
		t.Errorf("once help lacks the pipeline note:\n%s", once)
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
