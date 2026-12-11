package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// AddGitLab adds the GitLab credential to the settings file, see add.
func AddGitLab(home string, c GitLab) error {
	return add(home, "gitlab", c.Host, c)
}

// AddGitHub adds the GitHub App to the settings file, see add.
func AddGitHub(home string, c GitHub) error {
	return add(home, "github", c.Host, c)
}

// add appends entry to the list under key in the settings file, see edit.
// It fails when the file has a credential for host.
func add(home, key, host string, entry any) error {
	return edit(home, func(file string, s Settings, settings map[string]json.RawMessage) error {
		if s.GitLabFor(host) != nil || s.GitHubFor(host) != nil {
			return fmt.Errorf("%s has a credential for %s", file, host)
		}
		var list []json.RawMessage
		if raw, ok := settings[key]; ok {
			if err := json.Unmarshal(raw, &list); err != nil {
				return fmt.Errorf("parse %s: %s: %w", file, key, err)
			}
		}
		encoded, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		settings[key], err = json.Marshal(append(list, encoded))
		return err
	})
}

// AddGitLabProjects appends the patterns the projects of the GitLab
// credential for host lack to them in the settings file, see edit. The
// credential's other fields are kept. It fails when the file has no GitLab
// credential for host.
func AddGitLabProjects(home, host string, patterns []string) error {
	return edit(home, func(file string, s Settings, settings map[string]json.RawMessage) error {
		if s.GitLabFor(host) == nil {
			return fmt.Errorf("%s has no gitlab credential for %s", file, host)
		}
		var list []map[string]json.RawMessage
		if err := json.Unmarshal(settings["gitlab"], &list); err != nil {
			return fmt.Errorf("parse %s: gitlab: %w", file, err)
		}
		for _, entry := range list {
			var entryHost string
			if err := json.Unmarshal(entry["host"], &entryHost); err != nil || entryHost != host {
				continue
			}
			var projects []string
			if raw, ok := entry["projects"]; ok {
				if err := json.Unmarshal(raw, &projects); err != nil {
					return fmt.Errorf("parse %s: gitlab: projects: %w", file, err)
				}
			}
			for _, p := range patterns {
				if !slices.Contains(projects, p) {
					projects = append(projects, p)
				}
			}
			encoded, err := json.Marshal(projects)
			if err != nil {
				return err
			}
			entry["projects"] = encoded
			break
		}
		var err error
		settings["gitlab"], err = json.Marshal(list)
		return err
	})
}

// edit reads the settings file, a missing one as empty, lets change modify
// its top-level keys, and writes it back with the other settings kept. The
// file's directory is created with mode 0700 when missing, and the file is
// written with mode 0600. A symbolic link to the file is followed. The file
// is left as it is when change fails.
func edit(home string, change func(file string, s Settings, settings map[string]json.RawMessage) error) error {
	file := Path(home)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	path, err := resolve(file)
	if err != nil {
		return err
	}

	var s Settings
	settings := map[string]json.RawMessage{}
	data, err := os.ReadFile(path)
	switch {
	case os.IsNotExist(err):
	case err != nil:
		return err
	default:
		if s, err = parse(file, data); err != nil {
			return err
		}
		if err := json.Unmarshal(data, &settings); err != nil {
			return fmt.Errorf("parse %s: %w", file, err)
		}
		if settings == nil {
			settings = map[string]json.RawMessage{}
		}
	}

	if err := change(file, s, settings); err != nil {
		return err
	}
	data, err = json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	return replace(path, append(data, '\n'))
}

// WriteKey writes a private key to a new file of the name in the settings
// file's directory, which is created with mode 0700 when missing, and
// returns the file's path. The file is written with mode 0600; an existing
// file is not replaced.
func WriteKey(home, name string, data []byte) (string, error) {
	if filepath.Base(name) != name || !filepath.IsLocal(name) {
		return "", fmt.Errorf("unexpected key file name %q", name)
	}
	dir := filepath.Dir(Path(home))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}

// resolve returns path with symbolic links resolved, or path itself when
// it does not exist.
func resolve(path string) (string, error) {
	target, err := filepath.EvalSymlinks(path)
	if err == nil {
		return target, nil
	}
	if _, lerr := os.Lstat(path); os.IsNotExist(lerr) {
		return path, nil
	}
	return "", err
}

// replace writes data to path with mode 0600 through a temporary file in
// its directory, so readers see either the old or the new content.
func replace(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
