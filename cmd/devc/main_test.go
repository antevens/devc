package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/antevens/devc/internal/config"
	"github.com/antevens/devc/internal/container"
	"github.com/antevens/devc/internal/forge"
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

	if err := config.AddGitLab(home, config.GitLab{Host: "gitlab.com", TokenCommand: "exit 3"}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(config.Path(home))
	if err != nil {
		t.Fatal(err)
	}
	err = credential(context.Background(), []string{"gitlab", "--token-command", "exit 1"}, io.Discard)
	for _, want := range []string{
		"credential: the gitlab credential for gitlab.com in " + config.Path(home) + " does not cover group/repo: gitlab token_command for gitlab.com: exit status 3",
		"credential: " + config.Path(home) + " keeps its gitlab credential for gitlab.com; edit the file to use another",
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("configured host: got %v, want an error containing %q", err, want)
		}
	}
	if after, _ := os.ReadFile(config.Path(home)); string(after) != string(before) {
		t.Errorf("checking the configured credential changed the settings:\n%s", after)
	}
}

func TestCredentialGitHubOptions(t *testing.T) {
	credentialWorkspace(t, "https://github.com/owner/repo.git")
	for _, args := range [][]string{{"github"}, {"github", "--app-id", "1"}, {"github", "--key", "k.pem"}} {
		err := credential(context.Background(), args, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "github needs --create, or --app-id and --key") {
			t.Errorf("%q: got %v", args, err)
		}
	}
}

// fakeGitLab serves the GitLab API devc credential checks a credential
// with: the token "admin" has the api scope and reads group/repo.
func fakeGitLab(t *testing.T) (string, *http.Client) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "admin" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.EscapedPath() {
		case "/api/v4/personal_access_tokens/self":
			fmt.Fprint(w, `{"scopes": ["api"]}`)
		case "/api/v4/projects/group%2Frepo":
			fmt.Fprint(w, `{"id": 10}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "https://"), srv.Client()
}

func TestCheckExisting(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	host, client := fakeGitLab(t)
	f := forge.Forge{Kind: forge.GitLab, Host: host, Project: "group/repo"}
	file := config.Path(home)
	clientFor := func(c config.GitLab) *forge.Client {
		fc := forge.NewClient(config.Settings{GitLab: []config.GitLab{c}}, home, "/src/repo")
		fc.HTTP = client
		return fc
	}
	covers := "The gitlab credential for " + host + " in " + file + " covers group/repo\n"
	tests := []struct {
		name       string
		credential config.GitLab
		opts       credentialOptions
		out        string
		errs       []string
		// projects are the credential's projects in the file afterwards.
		projects []string
	}{
		{"covers", config.GitLab{Host: host, TokenCommand: "echo admin"}, credentialOptions{}, covers, nil, nil},
		{"same options", config.GitLab{Host: host, TokenCommand: "echo admin", Projects: []string{"group/*"}},
			credentialOptions{tokenCommand: "echo admin", projects: []string{"group/*"}}, covers, nil, []string{"group/*"}},
		{"other token command", config.GitLab{Host: host, TokenCommand: "echo admin"}, credentialOptions{tokenCommand: "echo other"}, covers,
			[]string{"keeps its gitlab credential for " + host + "; edit the file to use another"}, nil},
		{"added projects", config.GitLab{Host: host, TokenCommand: "echo admin", Projects: []string{"group/*"}},
			credentialOptions{projects: []string{"group/*", "group/sub/*", "other/*", "other/*"}},
			"Added the projects patterns group/sub/*, other/* to the gitlab credential for " + host + " in " + file + "\n" + covers,
			nil, []string{"group/*", "group/sub/*", "other/*"}},
		{"first projects", config.GitLab{Host: host, TokenCommand: "echo admin"}, credentialOptions{projects: []string{"other/*"}}, "",
			[]string{"does not cover group/repo: group/repo would match none of its projects with other/*; add a pattern matching it too"}, nil},
		{"projects", config.GitLab{Host: host, TokenCommand: "echo admin", Projects: []string{"other/*"}}, credentialOptions{}, "",
			[]string{"does not cover group/repo: group/repo matches none of its projects; add a pattern matching it"}, []string{"other/*"}},
		{"rejected token", config.GitLab{Host: host, TokenCommand: "echo other"}, credentialOptions{projects: []string{"group/*"}}, "",
			[]string{"does not cover group/repo: check the token printed by the gitlab token_command"}, nil},
	}
	for _, tt := range tests {
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := config.AddGitLab(home, tt.credential); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err := checkExisting(context.Background(), clientFor(tt.credential), f, tt.opts, home, &out)
		if out.String() != tt.out {
			t.Errorf("%s: output %q, want %q", tt.name, out.String(), tt.out)
		}
		if len(tt.errs) == 0 && err != nil {
			t.Errorf("%s: %v", tt.name, err)
		}
		for _, want := range tt.errs {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: got %v, want an error containing %q", tt.name, err, want)
			}
		}
		s, err := config.Load(home)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.GitLabFor(host).Projects; !slices.Equal(got, tt.projects) {
			t.Errorf("%s: projects in the file %v, want %v", tt.name, got, tt.projects)
		}
	}

	app := config.GitHub{Host: "github.com", AppID: "1", PrivateKeyFile: "~/missing.pem"}
	fc := forge.NewClient(config.Settings{GitHub: []config.GitHub{app}}, home, "/src/repo")
	github := forge.Forge{Kind: forge.GitHub, Host: "github.com", Project: "owner/repo"}
	same := credentialOptions{appID: "1", keyFile: filepath.Join(home, "missing.pem")}
	err := checkExisting(context.Background(), fc, github, same, home, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "credential: the GitHub App 1 for github.com in "+file+" does not cover owner/repo: read GitHub App private key") ||
		strings.Contains(err.Error(), "keeps its") {
		t.Errorf("GitHub App without its key: %v", err)
	}
	err = checkExisting(context.Background(), fc, github, credentialOptions{appID: "2"}, home, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "keeps its GitHub App 1 for github.com") {
		t.Errorf("another GitHub App: %v", err)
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
