package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/antevens/devc/internal/assets"
	"github.com/antevens/devc/internal/container"
)

// VolumeLabel is set on the Claude state volume to its workspace folder.
const VolumeLabel = "devc.workspace"

// StateEntries are the directories of ~/.claude kept in the Claude state
// volume: session transcripts and memory, checkpoints, plans, todos and
// tasks.
var StateEntries = []string{"projects", "file-history", "plans", "todos", "tasks"}

// maxVolumeBase caps the bytes of the workspace folder's name in a volume
// name.
const maxVolumeBase = 64

// Volume returns the name of the workspace's Claude state volume, made of
// the workspace folder's name and a hash of its path.
func Volume(workspace string) string {
	sum := sha256.Sum256([]byte(workspace))
	base := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '.' || r == '-' {
			return r
		}
		return '-'
	}, filepath.Base(workspace))
	if len(base) > maxVolumeBase {
		base = base[:maxVolumeBase]
	}
	return "devc-claude-" + base + "-" + hex.EncodeToString(sum[:6])
}

// CreateVolume creates the workspace's Claude state volume unless it exists.
func CreateVolume(workspace string) error {
	return container.CreateVolume(Volume(workspace), VolumeLabel+"="+workspace)
}

// Mount returns the devcontainer CLI --mount value mounting the workspace's
// Claude state volume at assets.ClaudeStateDir. The volume is external, so
// Docker Compose uses it under its own name.
func Mount(workspace string) string {
	return "type=volume,source=" + Volume(workspace) + ",target=" + assets.ClaudeStateDir + ",external=true"
}

// LinkState links StateEntries of ~/.claude in the container to the Claude
// state volume, owned by the remote user, so sessions can be resumed after
// the container is recreated. Containers mounting ~/.claude keep the state
// in that mount and are left alone. Containers created without the volume
// get an error.
func LinkState(c *container.Container) error {
	config := path.Join(c.Home, ".claude")
	if c.OverlapsMount(config) {
		return nil
	}
	if !c.HasMount(assets.ClaudeStateDir) {
		return errors.New("the container has no volume for Claude sessions, so they are lost when it is recreated; devc rebuild recreates it with one")
	}
	owner := fmt.Sprintf("%d:%d", c.UID, c.GID)
	out, err := c.Output("root", "stat", "-c", "%u:%g", assets.ClaudeStateDir)
	if err != nil {
		return fmt.Errorf("stat %s: %w", assets.ClaudeStateDir, err)
	}
	if strings.TrimSpace(string(out)) != owner {
		if out, err := c.Run("root", "chown", "-R", owner, assets.ClaudeStateDir); err != nil {
			return fmt.Errorf("chown %s: %w: %s", assets.ClaudeStateDir, err, strings.TrimSpace(string(out)))
		}
	}
	args := append([]string{"bash", "-c", string(assets.LinkClaudeState), "link-claude-state", assets.ClaudeStateDir, config}, StateEntries...)
	if out, err := c.Run(c.User, args...); err != nil {
		return fmt.Errorf("link Claude session state: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
