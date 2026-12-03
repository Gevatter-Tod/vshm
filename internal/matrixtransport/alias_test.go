package matrixtransport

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

func writeCLICredentials(t *testing.T, homeserver, token string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".local", "share", "matrix-commander-rs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	creds := map[string]string{
		"homeserver":   homeserver,
		"user_id":      "@vshm:example.org",
		"access_token": token,
	}
	data, err := json.Marshal(creds)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "credentials.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestIsRoomIDAndAlias(t *testing.T) {
	tests := []struct {
		in        string
		wantID    bool
		wantAlias bool
	}{
		{"!abc:example.org", true, false},
		{"#alerts:example.org", false, true},
		{"alerts:example.org", false, false},
		{"", false, false},
	}
	for _, tt := range tests {
		if got := IsRoomID(tt.in); got != tt.wantID {
			t.Errorf("IsRoomID(%q) = %v, want %v", tt.in, got, tt.wantID)
		}
		if got := IsRoomAlias(tt.in); got != tt.wantAlias {
			t.Errorf("IsRoomAlias(%q) = %v, want %v", tt.in, got, tt.wantAlias)
		}
	}
}

func TestResolveRoomPassesThroughRoomID(t *testing.T) {
	got, err := ResolveRoom(context.Background(), "!abc:example.org", nil)
	if err != nil {
		t.Fatalf("ResolveRoom: %v", err)
	}
	if got != "!abc:example.org" {
		t.Fatalf("ResolveRoom = %q, want !abc:example.org", got)
	}
}

func TestResolveRoomRejectsMissingSigil(t *testing.T) {
	if _, err := ResolveRoom(context.Background(), "alerts:example.org", nil); err == nil {
		t.Fatal("ResolveRoom should reject an identifier without ! or # sigil")
	} else if !strings.Contains(err.Error(), "invalid room identifier") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestResolveAliasViaHomeserver(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"room_id": "!xyz:example.org",
			"servers": []string{"example.org"},
		})
	}))
	defer srv.Close()
	writeCLICredentials(t, srv.URL, "secret-token")

	got, err := ResolveRoom(context.Background(), "#alerts:example.org", nil)
	if err != nil {
		t.Fatalf("ResolveRoom: %v", err)
	}
	if got != "!xyz:example.org" {
		t.Fatalf("ResolveRoom = %q, want !xyz:example.org", got)
	}
	wantPath := "/_matrix/client/v3/directory/room/%23alerts:example.org"
	if gotPath != wantPath {
		t.Errorf("request path = %q, want %q", gotPath, wantPath)
	}
	if gotAuth != "Bearer secret-token" {
		t.Errorf("Authorization header = %q, want Bearer token", gotAuth)
	}
}

func TestResolveAliasNotFound(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]string{"errcode": "M_NOT_FOUND", "error": "Room alias not found"})
	}))
	defer srv.Close()
	writeCLICredentials(t, srv.URL, "secret-token")

	_, err := ResolveRoom(context.Background(), "#missing:example.org", nil)
	if err == nil {
		t.Fatal("ResolveRoom should fail for an unknown alias")
	}
	if !strings.Contains(err.Error(), "404") {
		t.Fatalf("error should mention the homeserver status, got: %v", err)
	}
}

func TestResolveAliasWithoutCredentials(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, err := ResolveRoom(context.Background(), "#alerts:example.org", nil); err == nil {
		t.Fatal("ResolveRoom should fail when credentials.json is missing")
	} else if !strings.Contains(err.Error(), "credentials") {
		t.Fatalf("error should mention the missing credentials, got: %v", err)
	}
}

func TestResolveAliasRejectsMalformedAlias(t *testing.T) {
	writeCLICredentials(t, "https://example.org", "secret-token")
	for _, bad := range []string{"#noserver", "#has space:example.org", "#!bang:example.org"} {
		if _, err := ResolveRoom(context.Background(), bad, nil); err == nil {
			t.Errorf("ResolveRoom(%q) should fail", bad)
		}
	}
}
