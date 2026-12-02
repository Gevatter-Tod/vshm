package config

import (
	"fmt"
	"os"
	"strings"
)

// SaveRoomID persists a resolved Matrix room ID as agent.room_id in the TOML
// config file at path, rewriting only the room_id line inside the [agent]
// section and preserving the rest of the file (comments, formatting, order).
// If [agent] has no active room_id key, one is inserted right after the
// [agent] header. The file keeps its original permissions.
func SaveRoomID(path, roomID string) error {
	if roomID == "" {
		return fmt.Errorf("room ID must not be empty")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read config file: %w", err)
	}

	lines := strings.Split(string(data), "\n")
	inAgent := false
	agentHeader := -1
	replaced := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			inAgent = trimmed == "[agent]"
			if inAgent && agentHeader == -1 {
				agentHeader = i
			}
			continue
		}
		if inAgent && !replaced && isRoomIDLine(trimmed) {
			indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
			lines[i] = indent + "room_id = \"" + roomID + "\""
			replaced = true
		}
	}
	if !replaced {
		if agentHeader == -1 {
			return fmt.Errorf("no [agent] section in %s", path)
		}
		inserted := make([]string, 0, len(lines)+1)
		inserted = append(inserted, lines[:agentHeader+1]...)
		inserted = append(inserted, "room_id = \""+roomID+"\"")
		inserted = append(inserted, lines[agentHeader+1:]...)
		lines = inserted
	}

	perm := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), perm); err != nil {
		return fmt.Errorf("write config file: %w", err)
	}
	return nil
}

// isRoomIDLine reports whether a trimmed line is an active room_id key
// (commented-out lines start with '#' and are not matched).
func isRoomIDLine(trimmed string) bool {
	if !strings.HasPrefix(trimmed, "room_id") {
		return false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "room_id"))
	return strings.HasPrefix(rest, "=")
}
