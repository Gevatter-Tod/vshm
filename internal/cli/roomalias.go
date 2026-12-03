package cli

import (
	"context"
	"fmt"

	"github.com/Gevatter-Tod/vshm/internal/config"
	"github.com/Gevatter-Tod/vshm/internal/logging"
	"github.com/Gevatter-Tod/vshm/internal/matrixtransport"
)

// ResolveConfiguredRoom detects whether agent.room_id in the config at
// configPath (the default path when empty) is a room alias (#...) instead of
// a room ID (!...). A room alias is resolved via the homeserver and the
// resolved room ID is persisted back into the config file, so that sending
// always uses the stored room ID. A plain room ID (or an empty value, which
// fails later as before) is returned unchanged and nothing is written.
func ResolveConfiguredRoom(ctx context.Context, configPath string) (string, error) {
	if configPath == "" {
		configPath = config.GetConfigPath()
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return "", fmt.Errorf("failed to load config: %w", err)
	}
	room := cfg.Agent.RoomID
	if room == "" || matrixtransport.IsRoomID(room) {
		return room, nil
	}
	logger := logging.New("vshm: ")
	resolved, err := matrixtransport.ResolveRoom(ctx, room, logger)
	if err != nil {
		return "", fmt.Errorf("cannot resolve room alias %s configured in %s: %w", room, configPath, err)
	}
	if err := config.SaveRoomID(configPath, resolved); err != nil {
		return "", fmt.Errorf("resolved room alias %s to %s but failed to persist it in %s: %w", room, resolved, configPath, err)
	}
	fmt.Printf("Resolved room alias %s to room ID %s (persisted in %s)\n", room, resolved, configPath)
	return resolved, nil
}

// ResolveRoomArg resolves an explicitly passed room alias to a room ID without
// touching the config file. Room IDs pass through unchanged.
func ResolveRoomArg(ctx context.Context, roomID string) (string, error) {
	return matrixtransport.ResolveRoom(ctx, roomID, logging.New("vshm: "))
}
