package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupFakeHomeserver(t *testing.T, roomID string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"room_id": roomID})
	}))
	t.Cleanup(srv.Close)

	home := t.TempDir()
	t.Setenv("HOME", home)
	credDir := filepath.Join(home, ".local", "share", "matrix-commander-rs")
	if err := os.MkdirAll(credDir, 0o700); err != nil {
		t.Fatal(err)
	}
	creds, err := json.Marshal(map[string]string{"homeserver": srv.URL, "access_token": "tok"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(credDir, "credentials.json"), creds, 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeRoomConfig(t *testing.T, roomID string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "vshm.toml")
	cfg := "[agent]\nhost_name = \"cli-test\"\ninterval = \"1m\"\ntimeout = \"5s\"\nreport_time = \"09:00\"\nroom_id = \"" + roomID + "\"\n"
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestResolveConfiguredRoomResolvesAndPersistsAlias(t *testing.T) {
	setupFakeHomeserver(t, "!resolved:example.org")
	cfgPath := writeRoomConfig(t, "#alerts:example.org")

	got, err := ResolveConfiguredRoom(context.Background(), cfgPath)
	if err != nil {
		t.Fatalf("ResolveConfiguredRoom: %v", err)
	}
	if got != "!resolved:example.org" {
		t.Fatalf("ResolveConfiguredRoom = %q, want !resolved:example.org", got)
	}

	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "room_id = \"!resolved:example.org\"") {
		t.Fatalf("resolved room ID not persisted in config, file:\n%s", data)
	}
}

func TestResolveConfiguredRoomKeepsRoomIDUntouched(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // no credentials: resolution must not be attempted
	cfgPath := writeRoomConfig(t, "!abc:example.org")

	got, err := ResolveConfiguredRoom(context.Background(), cfgPath)
	if err != nil {
		t.Fatalf("ResolveConfiguredRoom: %v", err)
	}
	if got != "!abc:example.org" {
		t.Fatalf("ResolveConfiguredRoom = %q, want !abc:example.org", got)
	}
	data, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(data), "room_id = \"!abc:example.org\"") {
		t.Fatalf("config file was modified, file:\n%s", data)
	}
}

func TestResolveRoomArg(t *testing.T) {
	setupFakeHomeserver(t, "!resolved:example.org")

	got, err := ResolveRoomArg(context.Background(), "#alerts:example.org")
	if err != nil {
		t.Fatalf("ResolveRoomArg alias: %v", err)
	}
	if got != "!resolved:example.org" {
		t.Fatalf("ResolveRoomArg alias = %q, want !resolved:example.org", got)
	}

	got, err = ResolveRoomArg(context.Background(), "!abc:example.org")
	if err != nil {
		t.Fatalf("ResolveRoomArg room ID: %v", err)
	}
	if got != "!abc:example.org" {
		t.Fatalf("ResolveRoomArg room ID = %q, want !abc:example.org", got)
	}

	if _, err := ResolveRoomArg(context.Background(), "no-sigil"); err == nil {
		t.Fatal("ResolveRoomArg should reject an identifier without sigil")
	}
}
