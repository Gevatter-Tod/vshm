package matrixtransport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Gevatter-Tod/vshm/internal/logging"
)

// Matrix identifier prefixes: room IDs start with '!', room aliases with '#'.
const (
	RoomIDPrefix    = "!"
	RoomAliasPrefix = "#"
)

// DefaultCredentialsPath is where matrix-commander-rs stores its login.
func DefaultCredentialsPath() string {
	return filepath.Join(os.Getenv("HOME"), ".local", "share", "matrix-commander-rs", "credentials.json")
}

// IsRoomID reports whether s looks like a Matrix room ID (!...).
func IsRoomID(s string) bool { return strings.HasPrefix(s, RoomIDPrefix) }

// IsRoomAlias reports whether s looks like a Matrix room alias (#...).
func IsRoomAlias(s string) bool { return strings.HasPrefix(s, RoomAliasPrefix) }

// roomAliasPattern matches #localpart:server (no whitespace).
var roomAliasPattern = regexp.MustCompile(`^#[^\s:]+:[^\s]+$`)

// cliCredentials mirrors the matrix-commander-rs credentials.json fields vshm needs.
type cliCredentials struct {
	Homeserver  string `json:"homeserver"`
	BaseURL     string `json:"base_url"`
	AccessToken string `json:"access_token"`
}

// ResolveRoom returns roomOrAlias unchanged when it already is a room ID and
// resolves a room alias via the homeserver otherwise.
func ResolveRoom(ctx context.Context, roomOrAlias string, logger *logging.Logger) (string, error) {
	if IsRoomID(roomOrAlias) {
		return roomOrAlias, nil
	}
	if !IsRoomAlias(roomOrAlias) {
		return "", fmt.Errorf("invalid room identifier %q: must be a room ID (%s...) or room alias (%s...)", roomOrAlias, RoomIDPrefix, RoomAliasPrefix)
	}
	return ResolveAlias(ctx, roomOrAlias, logger)
}

// ResolveAlias resolves a Matrix room alias (#room:server) to its room ID via
// the directory endpoint of the homeserver taken from the matrix-commander-rs
// credentials. The access token is never logged or included in errors.
func ResolveAlias(ctx context.Context, alias string, logger *logging.Logger) (string, error) {
	if !roomAliasPattern.MatchString(alias) {
		return "", fmt.Errorf("invalid room alias %q (want #localpart:server)", alias)
	}
	creds, err := loadCLICredentials()
	if err != nil {
		return "", err
	}
	base := creds.Homeserver
	if base == "" {
		base = creds.BaseURL
	}
	if base == "" {
		return "", errors.New("matrix-commander-rs credentials contain no homeserver URL")
	}
	if creds.AccessToken == "" {
		return "", errors.New("matrix-commander-rs credentials contain no access token")
	}
	base = strings.TrimRight(base, "/")

	client := &http.Client{Timeout: DefaultValidateTimeout}
	for _, version := range []string{"v3", "r0"} {
		endpoint := fmt.Sprintf("%s/_matrix/client/%s/directory/room/%s", base, version, url.PathEscape(alias))
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return "", fmt.Errorf("build alias resolution request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+creds.AccessToken)
		req.Header.Set("Accept", "application/json")

		resp, err := client.Do(req)
		if err != nil {
			return "", fmt.Errorf("resolve alias %s via %s: %w", alias, base, err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if readErr != nil {
			return "", fmt.Errorf("read alias resolution response: %w", readErr)
		}
		if resp.StatusCode == http.StatusNotFound && version == "v3" {
			continue // older homeservers only expose the r0 directory endpoint
		}
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("resolve alias %s via %s: homeserver returned %s", alias, base, resp.Status)
		}
		var dir struct {
			RoomID string `json:"room_id"`
		}
		if err := json.Unmarshal(body, &dir); err != nil {
			return "", fmt.Errorf("parse alias resolution response: %w", err)
		}
		if !IsRoomID(dir.RoomID) {
			return "", fmt.Errorf("resolve alias %s via %s: homeserver returned invalid room ID %q", alias, base, dir.RoomID)
		}
		if logger != nil {
			logger.Printf("resolved room alias %s to room ID %s", alias, dir.RoomID)
		}
		return dir.RoomID, nil
	}
	return "", fmt.Errorf("resolve alias %s via %s: no directory endpoint answered", alias, base)
}

// loadCLICredentials reads the matrix-commander-rs credentials.json.
func loadCLICredentials() (cliCredentials, error) {
	path := DefaultCredentialsPath()
	data, err := os.ReadFile(path)
	if err != nil {
		return cliCredentials{}, fmt.Errorf("read matrix-commander-rs credentials %s: %w", path, err)
	}
	var creds cliCredentials
	if err := json.Unmarshal(data, &creds); err != nil {
		return cliCredentials{}, fmt.Errorf("parse matrix-commander-rs credentials %s: %w", path, err)
	}
	return creds, nil
}
