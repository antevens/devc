package share

import (
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCopies(t *testing.T) {
	tests := []struct {
		source, target string
		want           bool
	}{
		{"/home/u/.claude", "/home/vscode/.claude", true},
		{"/home/u/.claude.json", "/home/vscode/.claude.json", true},
		{"/home/u/.claude/agents", "/home/vscode/.claude/agents", true},
		{"/home/u/.ai", "/home/vscode/.ai", true},
		{"/home/u/.gitconfig", "/home/vscode/.gitconfig", true},
		{"/home/u/.docker", "/home/vscode/.docker", true},
		{"/home/u/.docker/config.json", "/home/vscode/.docker/config.json", true},
		{"/home/u/.claude", "/root/.claude", false},
		{"/home/u/.claude", "/home/vscode/.claude-host", false},
		{"/home/u/.gemini", "/home/vscode/.gemini", false},
		{"/home/u/.kube", "/home/vscode/.kube", false},
		{"/home/u/.m2/repository", "/home/vscode/.m2/repository", false},
		{"/other/.claude", "/home/vscode/.claude", false},
	}
	for _, tt := range tests {
		if got := Copies(tt.source, tt.target, "/home/u", "/home/vscode"); got != tt.want {
			t.Errorf("Copies(%s, %s) = %v, want %v", tt.source, tt.target, got, tt.want)
		}
	}
}

func TestFilterDockerConfig(t *testing.T) {
	in := `{"auths":{"ghcr.io":{},"Upload.example.com":{}},"credHelpers":{"upload-registry":"gcr","docker.io":"pass"},"other":1}`
	out, err := filterDockerConfig([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"auths":       map[string]any{"ghcr.io": map[string]any{}},
		"credHelpers": map[string]any{"docker.io": "pass"},
		"other":       float64(1),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestWithoutCredentials(t *testing.T) {
	in := `[user]
	name = Test
[credential]
	helper = store
[credential "https://gitlab.example.com"]
	helper = !glab auth git-credential
	username = me
[url "https://example.com/"]
	insteadOf = git@example.com:
[credential]
	useHttpPath = true
`
	want := `[user]
	name = Test
[url "https://example.com/"]
	insteadOf = git@example.com:
`
	out, err := withoutCredentials([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}

	plain := "[user]\n\tname = Test\n"
	if out, err := withoutCredentials([]byte(plain)); err != nil || string(out) != plain {
		t.Errorf("without credentials: %q, %v", out, err)
	}
	if _, err := withoutCredentials([]byte("[broken")); err == nil {
		t.Error("invalid config accepted")
	}
}

func TestMicrok8sConfig(t *testing.T) {
	tests := []struct {
		name    string
		script  string
		want    string
		wantErr string
	}{
		{"not installed", "", "", ""},
		{"config", "echo 'apiVersion: v1'", "apiVersion: v1\n", ""},
		{"stderr", "echo 'Insufficient permissions to access MicroK8s.' >&2; exit 1", "", "Insufficient permissions to access MicroK8s."},
		{"stdout", "echo 'microk8s is not running.'; exit 1", "", "microk8s is not running."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.script != "" {
				script := "#!/bin/sh\n" + tt.script + "\n"
				if err := os.WriteFile(filepath.Join(dir, "microk8s"), []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PATH", dir)
			got, err := microk8sConfig()
			if string(got) != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
			switch {
			case tt.wantErr == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Errorf("error %v, want one containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestWatch(t *testing.T) {
	home := t.TempDir()
	dotfiles := filepath.Join(home, "dotfiles")
	claude := filepath.Join(home, ".claude")
	skills := filepath.Join(dotfiles, "skills")
	for _, dir := range []string{
		filepath.Join(skills, "synced"), filepath.Join(skills, "mine"),
		filepath.Join(claude, "projects"), filepath.Join(home, ".ai"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	settings := filepath.Join(dotfiles, "settings.json")
	if err := os.WriteFile(settings, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(settings, filepath.Join(claude, "settings.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(skills, filepath.Join(claude, "skills")); err != nil {
		t.Fatal(err)
	}

	changed := make(chan string, 10)
	w, err := Watch(home, slog.New(slog.NewTextHandler(io.Discard, nil)), func(tr Tree) { changed <- tr.Name })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	expect := func(want string) {
		t.Helper()
		select {
		case got := <-changed:
			if got != want {
				t.Errorf("changed %s, want %s", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no change reported for %s", want)
		}
	}
	write := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(time.Now().String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// A symlink target outside the tree is watched.
	write(settings)
	expect(".claude")
	write(filepath.Join(skills, "mine", "SKILL.md"))
	expect(".claude")
	write(filepath.Join(home, ".ai", "prefs.md"))
	expect(".ai")

	// Skipped entries are not, at any depth and behind symlinks, including
	// ones created later.
	write(filepath.Join(claude, "projects", "session.jsonl"))
	write(filepath.Join(claude, "history.jsonl"))
	write(filepath.Join(skills, "synced", "SKILL.md"))
	if err := os.Mkdir(filepath.Join(skills, ".trash"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(skills, ".trash", "SKILL.md"))
	select {
	case got := <-changed:
		t.Errorf("change reported for skipped entries in %s", got)
	case <-time.After(3 * debounce):
	}
}
