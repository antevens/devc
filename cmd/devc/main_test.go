package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antevens/devc/internal/config"
	"github.com/antevens/devc/internal/container"
)

func TestCompletion(t *testing.T) {
	var buf bytes.Buffer
	if err := completion(&buf, []string{"zsh"}); err == nil {
		t.Error("zsh: want an error")
	}
	if err := completion(&buf, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not installed")
	}
	words := append(append([]string{}, commands...), "--no-history", "--no-sysbox", "--help", "--version")
	keyFile := filepath.Join(t.TempDir(), "app.pem")
	if err := os.WriteFile(keyFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		words []string
		want  []string
	}{
		{[]string{""}, words},
		{[]string{"--no"}, []string{"--no-history", "--no-sysbox"}},
		{[]string{"credential", ""}, []string{"gitlab", "github"}},
		{[]string{"help", "c"}, []string{"credential"}},
		{[]string{"credential", "gitlab", "--"}, []string{"--host", "--token-command", "--project"}},
		{[]string{"credential", "github", "--host", "github.com", "--"}, []string{"--host", "--create", "--app-id", "--key"}},
		{[]string{"credential", "github", "--key", keyFile[:len(keyFile)-2]}, []string{keyFile}},
		{[]string{"credential", "gitlab", "--host", ""}, nil},
	}
	for _, tt := range tests {
		quoted := make([]string, len(tt.words))
		for i, w := range tt.words {
			quoted[i] = "'" + w + "'"
		}
		script := fmt.Sprintf("%sCOMP_WORDS=(devc %s)\nCOMP_CWORD=%d\n_devc_complete\nprintf '%%s\\n' \"${COMPREPLY[@]}\"\n",
			buf.String(), strings.Join(quoted, " "), len(tt.words))
		out, err := exec.Command("bash", "-c", script).Output()
		if err != nil {
			t.Fatal(err)
		}
		if want := strings.Join(tt.want, "\n") + "\n"; string(out) != want {
			t.Errorf("completions of %q: got %q, want %q", tt.words, out, want)
		}
	}
}

func TestReport(t *testing.T) {
	if got := report(nil); got != 0 {
		t.Errorf("nil: %d", got)
	}
	err := exec.Command("sh", "-c", "exit 3").Run()
	if got := report(err); got != 3 {
		t.Errorf("exit 3: %d", got)
	}
	if got := report(fmt.Errorf("gitlab token_command for gitlab.com: %w", err)); got != 1 {
		t.Errorf("wrapped exit 3: %d", got)
	}
}

func TestRunHelp(t *testing.T) {
	for _, args := range [][]string{nil, {"--help"}, {"--version"}, {"help", "credential"}, {"credential", "--help"}, {"credential", "github", "-h"}} {
		if got := run(context.Background(), args); got != 0 {
			t.Errorf("run(%v) = %d", args, got)
		}
	}
	if got := run(context.Background(), []string{"help", "nothing"}); got != 1 {
		t.Errorf("help for an unknown command: %d", got)
	}
}

// TestHelp checks the help topics, with lines of at most 80 columns apart
// from those holding only a URL.
func TestHelp(t *testing.T) {
	var out bytes.Buffer
	if err := help(&out, []string{"credential"}); err != nil || out.String() != credentialUsage {
		t.Errorf("help credential: %v\n%s", err, out.String())
	}
	for line := range strings.Lines(credentialUsage) {
		line = strings.TrimSuffix(line, "\n")
		if url := strings.TrimSpace(line); strings.HasPrefix(url, "https://") && !strings.Contains(url, " ") {
			continue
		}
		if len(line) > 80 {
			t.Errorf("line of %d columns: %s", len(line), line)
		}
	}
}

// credentialWorkspace makes a git repository with the remote url the
// current directory, with a temporary home directory, and returns the home.
func credentialWorkspace(t *testing.T, url string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("DEVC_CONFIG", "")
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", url}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	t.Chdir(dir)
	return home
}

func TestCredentialArguments(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{nil, "missing gitlab or github"},
		{[]string{"bitbucket"}, "unknown forge bitbucket"},
		{[]string{"gitlab", "--app-id", "1"}, "flag provided but not defined: -app-id"},
		{[]string{"github", "--token-command", "x"}, "flag provided but not defined: -token-command"},
		{[]string{"gitlab", "extra"}, "unexpected argument extra"},
		{[]string{"github", "--app-id", "1"}, "github needs --create, or --app-id and --key"},
		{[]string{"github"}, "github needs --create, or --app-id and --key"},
		{[]string{"github", "--create", "--key", "k.pem"}, "--create registers a new GitHub App, it takes no --app-id or --key"},
		{[]string{"gitlab", "--create"}, "flag provided but not defined: -create"},
		{[]string{"gitlab", "--project", "group/["}, "--project group/[: syntax error in pattern"},
	}
	for _, tt := range tests {
		var out bytes.Buffer
		err := credential(context.Background(), tt.args, &out)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%q: got %v, want an error containing %q", tt.args, err, tt.want)
		}
		if out.Len() != 0 {
			t.Errorf("%q: wrote %q", tt.args, out.String())
		}
	}
}

func TestCredentialWorkspace(t *testing.T) {
	home := credentialWorkspace(t, "git@gitlab.com:group/repo.git")
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"github", "--app-id", "1", "--key", "k.pem"}, "has no git remote that can be on a github host"},
		{[]string{"gitlab", "--host", "gitlab.example.com"}, "has no git remote on gitlab.example.com, or gitlab.example.com is not a gitlab host"},
		{[]string{"gitlab", "--project", "other/*"}, "group/repo matches no --project pattern"},
	}
	for _, tt := range tests {
		err := credential(context.Background(), tt.args, io.Discard)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%q: got %v, want an error containing %q", tt.args, err, tt.want)
		}
	}
	if _, err := os.Stat(config.Path(home)); !os.IsNotExist(err) {
		t.Errorf("refused credentials created the settings file: %v", err)
	}

	if err := config.AddGitLab(home, config.GitLab{Host: "gitlab.com", TokenCommand: "pass x"}); err != nil {
		t.Fatal(err)
	}
	err := credential(context.Background(), []string{"gitlab", "--token-command", "exit 1"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "has a credential for gitlab.com") {
		t.Errorf("configured host: got %v", err)
	}
}

func TestConfirm(t *testing.T) {
	targets := []container.Summary{{ID: "0123456789abcdef", Name: "repo-app-1"}}
	for answer, want := range map[string]bool{"y\n": true, "YES\n": true, "n\n": false, "\n": false, "": false, "yep\n": false} {
		var out bytes.Buffer
		got, err := confirm(strings.NewReader(answer), &out, targets, "/src/repo")
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("answer %q: got %v, want %v", answer, got, want)
		}
		if !strings.Contains(out.String(), "repo-app-1 (0123456789ab) for /src/repo") {
			t.Errorf("prompt lacks the devcontainer:\n%s", out.String())
		}
	}
}
