package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const roomIDLine = "room_id = \"!xyz:example.org\""

func TestSaveRoomIDReplacesExisting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vshm.toml")
	original := "# top comment\n[agent]\nhost_name = \"my-server\"\nroom_id = \"#alerts:example.org\"\ninterval = \"30m\"\n\n[metrics]\nmounts = [\"/\"]\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := SaveRoomID(path, "!xyz:example.org"); err != nil {
		t.Fatalf("SaveRoomID: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if !strings.Contains(got, roomIDLine) {
		t.Fatalf("resolved room ID not written, file:\n%s", got)
	}
	if strings.Contains(got, "#alerts") {
		t.Fatalf("old alias still present, file:\n%s", got)
	}
	for _, want := range []string{"# top comment", "[agent]", "host_name = \"my-server\"", "interval = \"30m\"", "[metrics]", "mounts = [\"/\"]"} {
		if !strings.Contains(got, want) {
			t.Fatalf("file lost %q, file:\n%s", want, got)
		}
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("permissions changed: %o", info.Mode().Perm())
	}
}

func TestSaveRoomIDInsertsWhenMissing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vshm.toml")
	original := "[agent]\nhost_name = \"my-server\"\n\n[metrics]\nmounts = [\"/\"]\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := SaveRoomID(path, "!xyz:example.org"); err != nil {
		t.Fatalf("SaveRoomID: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) < 3 || lines[0] != "[agent]" || lines[1] != roomIDLine || lines[2] != "host_name = \"my-server\"" {
		t.Fatalf("room_id not inserted after [agent], file:\n%s", data)
	}
}

func TestSaveRoomIDNoAgentSection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vshm.toml")
	if err := os.WriteFile(path, []byte("[metrics]\nmounts = [\"/\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveRoomID(path, "!xyz:example.org"); err == nil {
		t.Fatal("SaveRoomID should fail without an [agent] section")
	}
}

func TestSaveRoomIDEmptyRoomID(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vshm.toml")
	if err := os.WriteFile(path, []byte("[agent]\nroom_id = \"#a:b\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveRoomID(path, ""); err == nil {
		t.Fatal("SaveRoomID should reject an empty room ID")
	}
}
