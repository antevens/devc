// Package config loads the devc settings and manages the shared devcontainer
// config used by repositories without their own.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/antevens/devc/internal/xdg"
)

// Settings is the optional devc config, ~/.config/devc/config.json.
type Settings struct {
	// RemoteControl makes sessions started with devc claude available in
	// the Claude apps.
	RemoteControl bool     `json:"remote_control"`
	GitLab        []GitLab `json:"gitlab"`
	GitHub        []GitHub `json:"github"`
}

// GitLab holds the credential used on the host to create fine-grained
// personal access tokens on a GitLab instance, and the projects they may
// cover.
type GitLab struct {
	Host string `json:"host"`
	// TokenCommand prints a token with the api scope, e.g.
	// "pass show gitlab/devc".
	TokenCommand string `json:"token_command"`
	// Projects lists path.Match patterns of the project paths a workspace's
	// token may cover. When set, the workspace's project must match one, and
	// the projects of its submodules that match are covered too. When unset,
	// tokens cover the workspace's project and all its submodule projects on
	// the host.
	Projects []string `json:"projects,omitempty"`
}

// Allows reports whether tokens may cover the project path: Projects is
// empty or one of its patterns matches the path.
func (g GitLab) Allows(project string) bool {
	if len(g.Projects) == 0 {
		return true
	}
	for _, pattern := range g.Projects {
		if ok, _ := path.Match(pattern, project); ok {
			return true
		}
	}
	return false
}

// GitHub holds the GitHub App used on the host to create installation
// tokens.
type GitHub struct {
	Host           string `json:"host"`
	AppID          string `json:"app_id"`
	PrivateKeyFile string `json:"private_key_file"`
	// User is the GitHub login devc review lists review requests for. When
	// unset, it is the App's owner if that is a user.
	User string `json:"user,omitempty"`
}

// Path returns the path of the devc settings file.
func Path(home string) string {
	return filepath.Join(xdg.ConfigDir(home), "config.json")
}

// Load reads the devc settings, which are optional.
func Load(home string) (Settings, error) {
	path := Path(home)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return Settings{}, nil
	}
	if err != nil {
		return Settings{}, err
	}
	return parse(path, data)
}

// parse decodes the settings read from path.
func parse(path string, data []byte) (Settings, error) {
	var s Settings
	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("parse %s: %w", path, err)
	}
	return s, nil
}

// ExpandHome expands a leading ~/ in path to the home directory.
func ExpandHome(path, home string) string {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return path
}

// GitLabFor returns the GitLab credential configured for host, nil if none
// is.
func (s Settings) GitLabFor(host string) *GitLab {
	for i := range s.GitLab {
		if s.GitLab[i].Host == host {
			return &s.GitLab[i]
		}
	}
	return nil
}

// GitHubFor returns the GitHub App configured for host, nil if none is.
func (s Settings) GitHubFor(host string) *GitHub {
	for i := range s.GitHub {
		if s.GitHub[i].Host == host {
			return &s.GitHub[i]
		}
	}
	return nil
}
