// Package share copies the user's files from the host home directory into a
// container and keeps them in sync while a session runs. Copies go one way;
// changes made in the container to the user's Claude and AI configuration
// are found by Changes and written to the host by Change.Save.
package share

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/antevens/devc/internal/archive"
	"github.com/antevens/devc/internal/assets"
	"github.com/antevens/devc/internal/container"
)

// Tree is a directory in the home directory that is copied into the
// container and re-copied when it changes.
type Tree struct {
	Name string
	// Skip lists entries that are not copied, with everything inside them,
	// as slash separated paths relative to the tree.
	Skip map[string]bool
}

// Trees are copied with symlinks dereferenced.
var Trees = []Tree{
	{
		Name: ".claude",
		Skip: map[string]bool{
			// Per-machine session state.
			"backups": true, "cache": true, "debug": true, "file-history": true,
			"history.jsonl": true, "ide": true, "logs": true, "paste-cache": true,
			"plans": true, "projects": true, "session-env": true, "sessions": true,
			"shell-snapshots": true, "statsig": true, "tasks": true, "telemetry": true,
			"todos": true,
			// Skills and plugins Claude Code syncs from claude.ai itself, and
			// the old versions it moves aside.
			"plugins/.trash": true, "plugins/synced": true,
			"skills/.staging": true, "skills/.trash": true, "skills/synced": true,
		},
	},
	{Name: ".ai"},
}

// files are copied when a session starts.
var files = []string{".claude.json"}

// gitConfigFile is copied when a session starts, without its credential
// sections.
const gitConfigFile = ".gitconfig"

// Copies reports whether Sync copies the host path source to the container
// path target: both are the same entry of the host and container home
// directories, under a top-level entry Sync copies with its own rules.
// Mounts of ~/.docker and ~/.gitconfig are among them: Sync shares only the
// filtered docker and git configs.
func Copies(source, target, home, containerHome string) bool {
	hostRel, err := filepath.Rel(home, source)
	if err != nil || !filepath.IsLocal(hostRel) {
		return false
	}
	containerRel, err := filepath.Rel(containerHome, target)
	if err != nil || !filepath.IsLocal(containerRel) || filepath.ToSlash(hostRel) != filepath.ToSlash(containerRel) {
		return false
	}
	first, _, _ := strings.Cut(filepath.ToSlash(hostRel), "/")
	if first == ".docker" || first == gitConfigFile {
		return true
	}
	for _, t := range Trees {
		if first == t.Name {
			return true
		}
	}
	for _, name := range files {
		if first == name {
			return true
		}
	}
	return false
}

// Copied records the version of each file of the shared trees copied into a
// container, by its archive name: its path relative to the home directory.
type Copied map[string]stamp

// stamp identifies a version of a file on the host by its size and
// modification time.
type stamp struct {
	size    int64
	modTime int64
}

func stampOf(info fs.FileInfo) stamp {
	return stamp{size: info.Size(), modTime: info.ModTime().UnixNano()}
}

// kubeFragment is where the host cluster's kubeconfig is copied in the
// container, relative to the remote user's home directory, before it is
// merged into ~/.kube/config.
const kubeFragment = ".local/state/devc/host.kubeconfig"

// Sync copies the shared trees and files into the remote user's home
// directory and merges the kubeconfig of microk8s on the host into
// ~/.kube/config. Entries the container bind mounts are left out, as copying
// them would write through to the host. Problems with optional files are written to
// warnings. It returns the versions of the files of the trees it copied.
func Sync(c *container.Container, home string, warnings io.Writer) (Copied, error) {
	copied := Copied{}
	record := func(name string, info fs.FileInfo) bool {
		copied[name] = stampOf(info)
		return true
	}
	a := archive.New(0, 0)
	for _, t := range Trees {
		if mounted(c, t.Name, warnings) {
			continue
		}
		if err := a.AddTreeFunc(t.Name, filepath.Join(home, t.Name), t.Skip, record); err != nil {
			return nil, err
		}
	}
	for _, name := range files {
		if mounted(c, name, warnings) {
			continue
		}
		if err := a.AddTree(name, filepath.Join(home, name), nil); err != nil {
			return nil, err
		}
	}
	if !mounted(c, gitConfigFile, warnings) {
		if err := addGitConfig(a, home); err != nil {
			fmt.Fprintf(warnings, "devc: not sharing ~/%s: %v\n", gitConfigFile, err)
		}
	}
	if !mounted(c, ".docker", warnings) {
		if err := addDockerConfig(a, home); err != nil {
			fmt.Fprintf(warnings, "devc: not sharing docker config: %v\n", err)
		}
	}
	kubeconfig, err := microk8sConfig()
	if err != nil {
		fmt.Fprintf(warnings, "devc: not sharing the microk8s kubeconfig: %v\n", err)
	}
	if kubeconfig != nil && (mounted(c, ".kube", warnings) || mounted(c, kubeFragment, warnings)) {
		kubeconfig = nil
	}
	if kubeconfig != nil {
		a.AddFile(kubeFragment, kubeconfig, 0o600)
	}
	if err := extract(c, a); err != nil {
		return nil, err
	}
	if kubeconfig != nil {
		if err := mergeKubeconfig(c); err != nil {
			fmt.Fprintf(warnings, "devc: not merging the microk8s kubeconfig: %v\n", err)
		}
	}
	return copied, nil
}

// SyncTree copies the files of one shared tree that changed on the host
// since copied into the remote user's home directory, unless the container
// bind mounts the tree, and records them in copied. Files that did not
// change on the host keep the changes made to them in the container.
func SyncTree(c *container.Container, home string, t Tree, copied Copied) error {
	if c.Overlaps(path.Join(c.Home, t.Name)) {
		return nil
	}
	changed := Copied{}
	a := archive.New(0, 0)
	if err := a.AddTreeFunc(t.Name, filepath.Join(home, t.Name), t.Skip, changedSince(copied, changed)); err != nil {
		return err
	}
	if err := extract(c, a); err != nil {
		return err
	}
	maps.Copy(copied, changed)
	return nil
}

// changedSince returns a filter for Archive.AddTreeFunc that accepts the
// files whose version differs from the one in copied and records their
// versions in changed.
func changedSince(copied, changed Copied) func(string, fs.FileInfo) bool {
	return func(name string, info fs.FileInfo) bool {
		s := stampOf(info)
		if old, ok := copied[name]; ok && old == s {
			return false
		}
		changed[name] = s
		return true
	}
}

// mounted reports whether the home directory entry name overlaps a bind mount
// of the container, and warns when it does.
func mounted(c *container.Container, name string, warnings io.Writer) bool {
	target := path.Join(c.Home, name)
	if !c.Overlaps(target) {
		return false
	}
	fmt.Fprintf(warnings, "devc: not copying ~/%s: %s overlaps a bind mount in the container\n", name, target)
	return true
}

// mergeKubeconfig merges the copied host kubeconfig into ~/.kube/config in
// the container, keeping its current context.
func mergeKubeconfig(c *container.Container) error {
	out, err := c.Run(c.User, "bash", "-c", string(assets.MergeKubeconfig), "merge-kubeconfig", path.Join(c.Home, kubeFragment))
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func extract(c *container.Container, a *archive.Archive) error {
	data, err := a.Bytes()
	if err != nil {
		return err
	}
	return c.ExtractHome(data)
}

// addGitConfig adds the host's git config without its credential sections:
// their helpers would answer for the host's credential stores, and store
// helpers would keep copies of the tokens git uses in the container.
func addGitConfig(a *archive.Archive, home string) error {
	src := filepath.Join(home, gitConfigFile)
	info, err := os.Stat(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	filtered, err := withoutCredentials(data)
	if err != nil {
		return err
	}
	a.AddFile(gitConfigFile, filtered, info.Mode().Perm())
	return nil
}

// withoutCredentials returns git config data without its credential and
// credential.<url> sections, using git to parse it.
func withoutCredentials(data []byte) ([]byte, error) {
	f, err := os.CreateTemp("", "devc-gitconfig-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}

	out, err := exec.Command("git", "config", "--file", f.Name(), "--null", "--name-only", "--get-regexp", `^credential\.`).Output()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return data, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read git config: %w", gitError(err))
	}
	var sections []string
	for key := range strings.SplitSeq(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		if section := key[:strings.LastIndex(key, ".")]; !slices.Contains(sections, section) {
			sections = append(sections, section)
		}
	}
	for _, section := range sections {
		if err := exec.Command("git", "config", "--file", f.Name(), "--remove-section", section).Run(); err != nil {
			return nil, fmt.Errorf("remove git config section %s: %w", section, gitError(err))
		}
	}
	return os.ReadFile(f.Name())
}

// gitError adds git's error output to err.
func gitError(err error) error {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && len(exitErr.Stderr) > 0 {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exitErr.Stderr)))
	}
	return err
}

// addDockerConfig adds the host's docker config without the credentials of
// registries containing "upload", leaving the container pull-only access.
func addDockerConfig(a *archive.Archive, home string) error {
	data, err := os.ReadFile(filepath.Join(home, ".docker", "config.json"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	filtered, err := filterDockerConfig(data)
	if err != nil {
		return err
	}
	a.AddFile(".docker/config.json", filtered, 0o444)
	return nil
}

// filterDockerConfig drops the registries whose name contains "upload",
// ignoring case, from a docker config.
func filterDockerConfig(data []byte) ([]byte, error) {
	var config map[string]any
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("parse docker config: %w", err)
	}
	for _, section := range []string{"auths", "credHelpers"} {
		entries, _ := config[section].(map[string]any)
		for registry := range entries {
			if strings.Contains(strings.ToLower(registry), "upload") {
				delete(entries, registry)
			}
		}
	}
	return json.MarshalIndent(config, "", "  ")
}

// microk8sConfig returns the output of microk8s config on the host, nil when
// microk8s is not in PATH. It returns an error with the command's message
// when microk8s config fails, such as when the user is not in the microk8s
// group or microk8s is not running.
func microk8sConfig() ([]byte, error) {
	if _, err := exec.LookPath("microk8s"); err != nil {
		return nil, nil
	}
	config, err := exec.Command("microk8s", "config").Output()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return config, nil
	case errors.As(err, &exit):
		message := bytes.TrimSpace(exit.Stderr)
		if len(message) == 0 {
			message = bytes.TrimSpace(config)
		}
		return nil, fmt.Errorf("microk8s config: %w: %s", err, message)
	default:
		return nil, fmt.Errorf("microk8s config: %w", err)
	}
}
