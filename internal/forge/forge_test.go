package forge

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/antevens/devc/internal/config"
)

func TestParseRemote(t *testing.T) {
	tests := []struct {
		url        string
		host, path string
		ssh        []string
		ok         bool
	}{
		{"https://github.com/owner/repo.git", "github.com", "owner/repo", []string{"git@github.com:", "ssh://git@github.com/"}, true},
		{"git@gitlab.com:group/sub/repo.git", "gitlab.com", "group/sub/repo", []string{"git@gitlab.com:", "ssh://git@gitlab.com/"}, true},
		{"ssh://git@gitlab.example.com:2222/group/repo", "gitlab.example.com", "group/repo",
			[]string{"git@gitlab.example.com:", "ssh://git@gitlab.example.com/", "ssh://git@gitlab.example.com:2222/"}, true},
		{"https://user@github.com/owner/repo/", "github.com", "owner/repo", []string{"git@github.com:", "ssh://git@github.com/"}, true},
		{"/srv/git/repo.git", "", "", nil, false},
		{"file:///srv/git/repo.git", "", "", nil, false},
		{"git@gitlab$(touch x):group/repo.git", "", "", nil, false},
		{"git@gitlab.com;id:group/repo.git", "", "", nil, false},
		{"git@-gitlab.com:group/repo.git", "", "", nil, false},
		{"ssh://git@[::1]/group/repo.git", "", "", nil, false},
		{"git@gitlab.com:group/a';id;'/repo.git", "", "", nil, false},
		{"https://gitlab.com/group/re%20po.git", "", "", nil, false},
		{"git@gitlab.com:group/\x1b[2Jrepo.git", "", "", nil, false},
		{"git@gitlab.com:group//repo.git", "", "", nil, false},
		{"git@gitlab.com:group/../repo.git", "", "", nil, false},
		{"https://gitlab.com/", "", "", nil, false},
	}
	for _, tt := range tests {
		r, ok := parseRemote(tt.url)
		if ok != tt.ok {
			t.Errorf("%s: ok = %v, want %v", tt.url, ok, tt.ok)
			continue
		}
		if !ok {
			continue
		}
		if r.host != tt.host || r.path != tt.path || !reflect.DeepEqual(r.sshURLs(), tt.ssh) {
			t.Errorf("%s: got %s %s %v, want %s %s %v", tt.url, r.host, r.path, r.sshURLs(), tt.host, tt.path, tt.ssh)
		}
	}
}

func TestDetect(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q")
	git("remote", "add", "mirror", "https://github.com/owner/mirror.git")
	git("remote", "add", "origin", "git@code.example.com:group/repo.git")
	git("remote", "add", "fork", "https://github.com/me/fork.git")
	if err := os.WriteFile(filepath.Join(dir, ".gitlab-ci.yml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	submodule := func(dir, name, path, url string) {
		t.Helper()
		file := filepath.Join(dir, ".gitmodules")
		for key, value := range map[string]string{"path": path, "url": url} {
			if out, err := exec.Command("git", "config", "--file", file, "submodule."+name+"."+key, value).CombinedOutput(); err != nil {
				t.Fatalf("git config: %v: %s", err, out)
			}
		}
	}
	submodule(dir, "lib", "lib", "../lib.git")
	submodule(dir, "vendor.abs", "vendor/abs", "https://code.example.com/other/abs.git")
	submodule(dir, "tool", "tool", "https://github.com/owner/tool.git")
	submodule(dir, "self", "self", "./")
	submodule(dir, "outside", "../outside", "../outside.git")
	if err := os.Mkdir(filepath.Join(dir, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	submodule(filepath.Join(dir, "lib"), "nested", "nested", "../nested.git")
	// Paths outside the workspace are not read.
	outside := filepath.Join(filepath.Dir(dir), "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	submodule(outside, "secret", "secret", "https://code.example.com/secret/repo.git")

	s := config.Settings{GitLab: []config.GitLab{{Host: "code.example.com"}}}
	want := []Forge{
		{Kind: GitLab, Host: "code.example.com", Project: "group/repo",
			Submodules: []string{"group/lib", "group/nested", "group/outside", "other/abs"},
			SSHURLs:    []string{"git@code.example.com:", "ssh://git@code.example.com/"}},
		{Kind: GitHub, Host: "github.com", Project: "owner/mirror", Submodules: []string{"owner/tool"},
			SSHURLs: []string{"git@github.com:", "ssh://git@github.com/"}},
	}
	if got := Detect(dir, s); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}

	plain := t.TempDir()
	if err := os.Mkdir(filepath.Join(plain, ".github"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := Detect(plain, config.Settings{}); !reflect.DeepEqual(got, []Forge{{Kind: GitHub, Host: "github.com"}}) {
		t.Errorf("from files: got %+v", got)
	}
}

func TestRemote(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	git("init", "-q")
	git("remote", "add", "origin", "git@code.example.com:group/repo.git")
	git("remote", "add", "mirror", "https://github.com/owner/mirror.git")
	git("remote", "add", "lab", "https://gitlab.com/group/lab.git")

	tests := []struct {
		kind          Kind
		host          string
		s             config.Settings
		wantHost      string
		wantProject   string
		wantAvailable bool
	}{
		{GitHub, "", config.Settings{}, "github.com", "owner/mirror", true},
		{GitLab, "", config.Settings{}, "gitlab.com", "group/lab", true},
		{GitLab, "code.example.com", config.Settings{}, "code.example.com", "group/repo", true},
		{GitHub, "code.example.com", config.Settings{}, "code.example.com", "group/repo", true},
		{GitHub, "code.example.com", config.Settings{GitLab: []config.GitLab{{Host: "code.example.com"}}}, "", "", false},
		{GitLab, "github.com", config.Settings{}, "", "", false},
		{GitLab, "other.example.com", config.Settings{}, "", "", false},
	}
	for _, tt := range tests {
		f, ok := Remote(dir, tt.kind, tt.host, tt.s)
		if ok != tt.wantAvailable || f.Host != tt.wantHost || f.Project != tt.wantProject || (ok && f.Kind != tt.kind) {
			t.Errorf("Remote(%s, %q) = %+v, %v, want %s %s, %v", tt.kind, tt.host, f, ok, tt.wantHost, tt.wantProject, tt.wantAvailable)
		}
	}
	if _, ok := Remote(t.TempDir(), GitLab, "", config.Settings{}); ok {
		t.Error("directory without git remotes: got a remote")
	}
}

func TestHasCredential(t *testing.T) {
	s := config.Settings{
		GitLab: []config.GitLab{{Host: "gitlab.example.com"}},
		GitHub: []config.GitHub{{Host: "github.com"}},
	}
	tests := []struct {
		f    Forge
		want bool
	}{
		{Forge{Kind: GitLab, Host: "gitlab.example.com"}, true},
		{Forge{Kind: GitHub, Host: "github.com"}, true},
		{Forge{Kind: GitLab, Host: "gitlab.com"}, false},
		{Forge{Kind: GitHub, Host: "gitlab.example.com"}, false},
	}
	for _, tt := range tests {
		if got := tt.f.HasCredential(s); got != tt.want {
			t.Errorf("%+v: got %v, want %v", tt.f, got, tt.want)
		}
	}
}

func TestExcludedSubmodules(t *testing.T) {
	s := config.Settings{GitLab: []config.GitLab{
		{Host: "gitlab.example.com", Projects: []string{"group/*"}},
		{Host: "gitlab.com"},
	}}
	subs := []string{"group/lib", "group/sub/lib", "other/lib"}
	tests := []struct {
		f    Forge
		want []string
	}{
		{Forge{Kind: GitLab, Host: "gitlab.example.com", Project: "group/repo", Submodules: subs}, []string{"group/sub/lib", "other/lib"}},
		{Forge{Kind: GitLab, Host: "gitlab.example.com", Project: "group/repo", Submodules: []string{"group/lib"}}, nil},
		{Forge{Kind: GitLab, Host: "gitlab.example.com", Project: "other/repo", Submodules: subs}, nil},
		{Forge{Kind: GitLab, Host: "gitlab.com", Project: "group/repo", Submodules: subs}, nil},
		{Forge{Kind: GitLab, Host: "gitlab.com", Submodules: subs}, nil},
		{Forge{Kind: GitLab, Host: "gitlab.other.com", Project: "group/repo", Submodules: subs}, nil},
		{Forge{Kind: GitHub, Host: "gitlab.com", Project: "group/repo", Submodules: subs}, nil},
	}
	for _, tt := range tests {
		if got := tt.f.ExcludedSubmodules(s); !slices.Equal(got, tt.want) {
			t.Errorf("%+v: got %v, want %v", tt.f, got, tt.want)
		}
	}
}

func TestResolveURL(t *testing.T) {
	tests := []struct {
		base, rel, want string
		ok              bool
	}{
		{"https://h.example/group/repo.git", "../lib.git", "https://h.example/group/lib.git", true},
		{"https://h.example/group/repo.git", "./sub", "https://h.example/group/repo.git/sub", true},
		{"git@h.example:group/repo.git", "../../other/x.git", "git@h.example:other/x.git", true},
		{"ssh://git@h.example:2222/group/repo/", "./../x", "ssh://git@h.example:2222/group/x", true},
		{"https://h.example/repo.git", "../../x.git", "", false},
		{"https://h.example", "../x.git", "", false},
		{"/srv/git/repo.git", "../x.git", "", false},
	}
	for _, tt := range tests {
		got, ok := resolveURL(tt.base, tt.rel)
		if got != tt.want || ok != tt.ok {
			t.Errorf("resolveURL(%s, %s) = %s, %v, want %s, %v", tt.base, tt.rel, got, ok, tt.want, tt.ok)
		}
	}
}

func TestContainerConfig(t *testing.T) {
	forges := []Forge{
		{Kind: GitHub, Host: "github.com", Project: "o/r", SSHURLs: []string{"git@github.com:"}},
		{Kind: GitLab, Host: "gitlab.com", Project: "g/r", SSHURLs: []string{"git@gitlab.com:"}},
	}
	tokens := []*Token{
		{Kind: GitHub, Host: "github.com", Token: "ghs_1"},
		{Kind: GitLab, Host: "gitlab.com", Token: "glpat_1"},
	}

	wantGit := "[credential \"https://github.com\"]\n\thelper = /opt/devc/git-credential-devc\n" +
		"[url \"https://github.com/\"]\n\tinsteadOf = git@github.com:\n" +
		"[credential \"https://gitlab.com\"]\n\thelper = /opt/devc/git-credential-devc\n" +
		"[url \"https://gitlab.com/\"]\n\tinsteadOf = git@gitlab.com:\n"
	if got := gitConfig(forges, tokens); got != wantGit {
		t.Errorf("gitConfig:\n%s\nwant:\n%s", got, wantGit)
	}
	if got := gitConfig(forges, nil); got != "" {
		t.Errorf("gitConfig without tokens:\n%s", got)
	}

	wantGlab := "git_protocol: https\nhost: gitlab.com\nhosts:\n" +
		"    gitlab.com:\n        api_host: gitlab.com\n        api_protocol: https\n        token: glpat_1\n"
	if got := glabConfig(tokens); got != wantGlab {
		t.Errorf("glabConfig:\n%s\nwant:\n%s", got, wantGlab)
	}
	if got := glabConfig(tokens[:1]); got != "" {
		t.Errorf("glabConfig without GitLab tokens:\n%s", got)
	}

	wantHosts := "github.com:\n    oauth_token: ghs_1\n    git_protocol: https\n    user: x-access-token\n"
	if got := ghHosts(tokens); got != wantHosts {
		t.Errorf("ghHosts:\n%s\nwant:\n%s", got, wantHosts)
	}
}
