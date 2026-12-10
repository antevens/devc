package claude

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/antevens/devc/internal/assets"
	"github.com/antevens/devc/internal/share"
)

func TestVolume(t *testing.T) {
	valid := regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]+$`)
	long := "/src/" + strings.Repeat("x", 300)
	for _, workspace := range []string{"/src/repo", "/src/my repo,x", "/", long} {
		name := Volume(workspace)
		if !valid.MatchString(name) {
			t.Errorf("Volume(%q) = %q, not a valid volume name", workspace, name)
		}
		if name != Volume(workspace) {
			t.Errorf("Volume(%q) is not stable", workspace)
		}
	}
	if got := Volume("/src/my repo,x"); !strings.HasPrefix(got, "devc-claude-my-repo-x-") {
		t.Errorf("Volume = %q, want the folder name made safe", got)
	}
	if got := len(Volume(long)); got > 100 {
		t.Errorf("Volume of a long folder name has %d bytes", got)
	}
	if Volume("/a/repo") == Volume("/b/repo") {
		t.Error("workspaces with the same folder name share a volume")
	}
}

func TestMount(t *testing.T) {
	// The devcontainer CLI's format for --mount.
	format := regexp.MustCompile(`^type=(bind|volume),source=([^,]+),target=([^,]+)(?:,external=(true|false))?$`)
	got := format.FindStringSubmatch(Mount("/src/my repo,x"))
	if got == nil {
		t.Fatalf("Mount = %q, not in the devcontainer CLI's format", Mount("/src/my repo,x"))
	}
	if got[1] != "volume" || got[2] != Volume("/src/my repo,x") || got[3] != assets.ClaudeStateDir || got[4] != "true" {
		t.Errorf("Mount fields = %q", got[1:])
	}
}

// Sync must never copy over the linked entries.
func TestStateEntriesNotShared(t *testing.T) {
	for _, tree := range share.Trees {
		if tree.Name != ".claude" {
			continue
		}
		for _, name := range StateEntries {
			if !tree.Skip[name] {
				t.Errorf("~/.claude/%s is shared and linked to the state volume", name)
			}
		}
		return
	}
	t.Fatal("~/.claude is not shared")
}

func TestLinkStateScript(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not found")
	}
	dir := t.TempDir()
	state, config := filepath.Join(dir, "state"), filepath.Join(dir, "home", ".claude")
	if err := os.Mkdir(state, 0o755); err != nil {
		t.Fatal(err)
	}
	link := func(names ...string) (string, error) {
		args := append([]string{"-c", string(assets.LinkClaudeState), "link-claude-state", state, config}, names...)
		out, err := exec.Command("bash", args...).CombinedOutput()
		return string(out), err
	}
	write := func(name string) {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	linked := func(name string) bool {
		target, err := os.Readlink(filepath.Join(config, name))
		return err == nil && target == filepath.Join(state, name)
	}

	// A config directory without the entries gets links to new directories.
	if out, err := link("projects", "todos"); err != nil {
		t.Fatalf("fresh: %v: %s", err, out)
	}
	for _, name := range []string{"projects", "todos"} {
		if !linked(name) {
			t.Errorf("fresh: %s is not linked", name)
		}
		if info, err := os.Stat(filepath.Join(state, name)); err != nil || !info.IsDir() {
			t.Errorf("fresh: %s has no directory in the state volume", name)
		}
	}
	if out, err := link("projects", "todos"); err != nil {
		t.Errorf("linked again: %v: %s", err, out)
	}

	// Entries written before linking move to the state volume.
	write(filepath.Join(config, "plans", "a.md"))
	if out, err := link("plans"); err != nil {
		t.Fatalf("existing directory: %v: %s", err, out)
	}
	if !linked("plans") {
		t.Error("existing directory: plans is not linked")
	}
	if _, err := os.Stat(filepath.Join(state, "plans", "a.md")); err != nil {
		t.Errorf("existing directory: files not moved: %v", err)
	}

	// Files in both places are left alone.
	write(filepath.Join(state, "tasks", "a"))
	write(filepath.Join(config, "tasks", "b"))
	if out, err := link("tasks", "file-history"); err == nil || !strings.Contains(out, "tasks") {
		t.Errorf("both have files: got %v: %s, want an error naming tasks", err, out)
	}
	for _, name := range []string{filepath.Join(state, "tasks", "a"), filepath.Join(config, "tasks", "b")} {
		if _, err := os.Stat(name); err != nil {
			t.Errorf("both have files: %v", err)
		}
	}
	if !linked("file-history") {
		t.Error("both have files: the other entries are not linked")
	}

	// Links elsewhere are replaced, other files refused.
	if err := os.Remove(filepath.Join(config, "projects")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, filepath.Join(config, "projects")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(config, "todos-file"))
	if err := os.Remove(filepath.Join(config, "todos")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(config, "todos-file"), filepath.Join(config, "todos")); err != nil {
		t.Fatal(err)
	}
	if out, err := link("projects", "todos"); err == nil || !strings.Contains(out, "not a directory") {
		t.Errorf("file: got %v: %s, want an error", err, out)
	}
	if !linked("projects") {
		t.Error("link elsewhere: projects is not linked")
	}
}
