package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestAddCreatesFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))

	gitlab := GitLab{Host: "gitlab.com", TokenCommand: "glab config get token --host gitlab.com"}
	if err := AddGitLab(home, gitlab); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]os.FileMode{filepath.Dir(Path(home)): os.ModeDir | 0o700, Path(home): 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != want {
			t.Errorf("%s: mode %v, want %v", path, info.Mode(), want)
		}
	}
	data, err := os.ReadFile(Path(home))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "projects") {
		t.Errorf("empty projects written:\n%s", data)
	}

	github := GitHub{Host: "github.com", AppID: "1", PrivateKeyFile: "~/k.pem"}
	if err := AddGitHub(home, github); err != nil {
		t.Fatal(err)
	}
	s, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	want := Settings{GitLab: []GitLab{gitlab}, GitHub: []GitHub{github}}
	if !reflect.DeepEqual(s, want) {
		t.Errorf("settings = %+v, want %+v", s, want)
	}
}

func TestAddKeepsSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	dotfiles := filepath.Join(home, "dotfiles")
	if err := os.MkdirAll(filepath.Join(home, "config", "devc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dotfiles, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dotfiles, "devc.json")
	config := `{"remote_control": true, "future": {"a": 1},
		"gitlab": [{"host": "gl.example.com", "token_command": "pass x", "projects": ["g/*"], "later": true}]}`
	if err := os.WriteFile(target, []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, Path(home)); err != nil {
		t.Fatal(err)
	}

	if err := AddGitLab(home, GitLab{Host: "gitlab.com", TokenCommand: "pass y"}); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(Path(home)); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("settings file is no longer a symbolic link: %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"remote_control": true,
		"future":         map[string]any{"a": 1.0},
		"gitlab": []any{
			map[string]any{"host": "gl.example.com", "token_command": "pass x", "projects": []any{"g/*"}, "later": true},
			map[string]any{"host": "gitlab.com", "token_command": "pass y"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("settings = %v\nwant %v", got, want)
	}

	for _, err := range []error{
		AddGitLab(home, GitLab{Host: "gl.example.com", TokenCommand: "pass z"}),
		AddGitHub(home, GitHub{Host: "gitlab.com", AppID: "1", PrivateKeyFile: "k.pem"}),
	} {
		if err == nil || !strings.Contains(err.Error(), "has a credential for") {
			t.Errorf("credential for a configured host: %v", err)
		}
	}
	after, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(data) {
		t.Errorf("refused additions changed the file:\n%s", after)
	}
}

func TestAddInvalidFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	if err := os.MkdirAll(filepath.Dir(Path(home)), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, config := range []string{"", "[]", `{"gitlab": {}}`} {
		if err := os.WriteFile(Path(home), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := AddGitLab(home, GitLab{Host: "gitlab.com", TokenCommand: "pass x"}); err == nil {
			t.Errorf("%q: want an error", config)
		}
		if data, _ := os.ReadFile(Path(home)); string(data) != config {
			t.Errorf("%q: file changed to %q", config, data)
		}
	}

	if err := os.Remove(Path(home)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "missing.json"), Path(home)); err != nil {
		t.Fatal(err)
	}
	if err := AddGitLab(home, GitLab{Host: "gitlab.com", TokenCommand: "pass x"}); err == nil {
		t.Error("dangling symbolic link: want an error")
	}
}

func TestAddGitLabProjects(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	if err := os.MkdirAll(filepath.Dir(Path(home)), 0o700); err != nil {
		t.Fatal(err)
	}
	config := `{"remote_control": true,
		"gitlab": [{"host": "gitlab.com", "token_command": "pass x", "later": true},
			{"host": "gl.example.com", "token_command": "pass y", "projects": ["g/*"]}]}`
	if err := os.WriteFile(Path(home), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := AddGitLabProjects(home, "gitlab.com", []string{"group/*", "group/sub/*"}); err != nil {
		t.Fatal(err)
	}
	if err := AddGitLabProjects(home, "gl.example.com", []string{"g/*", "h/*"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(Path(home))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"remote_control": true,
		"gitlab": []any{
			map[string]any{"host": "gitlab.com", "token_command": "pass x", "later": true, "projects": []any{"group/*", "group/sub/*"}},
			map[string]any{"host": "gl.example.com", "token_command": "pass y", "projects": []any{"g/*", "h/*"}},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("settings = %v\nwant %v", got, want)
	}

	if err := AddGitLabProjects(home, "github.com", []string{"group/*"}); err == nil || !strings.Contains(err.Error(), "no gitlab credential") {
		t.Errorf("host without a credential: %v", err)
	}
	if after, _ := os.ReadFile(Path(home)); string(after) != string(data) {
		t.Errorf("refused change changed the file:\n%s", after)
	}
}

func TestWriteKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))

	path, err := WriteKey(home, "github-app-devc.pem", []byte("key"))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, "config", "devc", "github-app-devc.pem"); path != want {
		t.Errorf("path = %s, want %s", path, want)
	}
	for path, want := range map[string]os.FileMode{filepath.Dir(path): os.ModeDir | 0o700, path: 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != want {
			t.Errorf("%s: mode %v, want %v", path, info.Mode(), want)
		}
	}

	if _, err := WriteKey(home, "github-app-devc.pem", []byte("other")); err == nil {
		t.Error("existing file: want an error")
	}
	if data, _ := os.ReadFile(path); string(data) != "key" {
		t.Errorf("existing file changed to %q", data)
	}
	for _, name := range []string{"../key.pem", "sub/key.pem", "", ".."} {
		if _, err := WriteKey(home, name, []byte("key")); err == nil {
			t.Errorf("%q: want an error", name)
		}
	}
}
