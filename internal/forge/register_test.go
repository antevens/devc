package forge

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antevens/devc/internal/config"
)

// lineWriter sends each write to a channel.
type lineWriter chan string

func (w lineWriter) Write(p []byte) (int, error) {
	w <- string(p)
	return len(p), nil
}

// fakeGitHubApps is a GitHub API registering Apps from manifests, where the
// code "good" converts to an App of owner, with the accounts owner and org
// and the public repository owner/public.
type fakeGitHubApps struct {
	mu          sync.Mutex
	conversions []string
}

func (g *fakeGitHubApps) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if r.Header.Get("Authorization") != "" {
		http.Error(w, "unexpected authorization", http.StatusBadRequest)
		return
	}
	code, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.EscapedPath(), "/api/v3/app-manifests/"), "/conversions")
	switch {
	case r.Method == http.MethodPost && ok:
		g.conversions = append(g.conversions, code)
		if code != "good" {
			http.Error(w, "Not Found", http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"id": 42, "slug": "devc-owner", "html_url": "https://gh.example/apps/devc-owner",
			"owner":       map[string]any{"login": "owner"},
			"permissions": map[string]string{"contents": "write", "pull_requests": "write", "metadata": "read"},
			"pem":         "-----BEGIN RSA PRIVATE KEY-----", "client_secret": "secret", "webhook_secret": nil,
		})
	case r.Method != http.MethodGet:
		http.NotFound(w, r)
	case r.URL.Path == "/api/v3/users/owner":
		json.NewEncoder(w).Encode(map[string]any{"login": "owner", "id": 5, "type": "User"})
	case r.URL.Path == "/api/v3/users/org":
		json.NewEncoder(w).Encode(map[string]any{"login": "org", "id": 6, "type": "Organization"})
	case r.URL.Path == "/api/v3/repos/owner/public":
		json.NewEncoder(w).Encode(map[string]any{"id": 11, "full_name": "owner/public"})
	case r.URL.Path == "/api/v3/repos/owner/broken":
		http.Error(w, "failed", http.StatusInternalServerError)
	default:
		http.NotFound(w, r)
	}
}

// fakeGitHubClient returns a client of a fake GitHub with Apps.
func fakeGitHubClient(t *testing.T) (*Client, string, *fakeGitHubApps) {
	t.Helper()
	g := &fakeGitHubApps{}
	host, client := fakeForge(t, g.ServeHTTP)
	fc := NewClient(config.Settings{}, t.TempDir(), "/src/repo")
	fc.HTTP = client
	return fc, host, g
}

// get returns the status, body and Location header of a GET request to the
// registration page, without following redirects.
func get(t *testing.T, target string) (int, string, string) {
	t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(target)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body), resp.Header.Get("Location")
}

// registration is a running RegisterGitHubApp.
type registration struct {
	page string
	errs chan error
	app  *GitHubApp
}

// startRegistration starts RegisterGitHubApp for the account and returns it
// once it has printed its page.
func startRegistration(t *testing.T, ctx context.Context, fc *Client, host string, account *GitHubAccount) *registration {
	t.Helper()
	out := make(lineWriter, 1)
	reg := &registration{errs: make(chan error, 1)}
	go func() {
		app, err := fc.RegisterGitHubApp(ctx, host, account, 11, out)
		reg.app = app
		reg.errs <- err
	}()
	var line string
	select {
	case line = <-out:
	case err := <-reg.errs:
		t.Fatalf("RegisterGitHubApp returned before printing the page: %v", err)
	}
	reg.page = regexp.MustCompile(`http://127\.0\.0\.1:\d+/[A-Z2-7]+/`).FindString(line)
	if reg.page == "" {
		t.Fatalf("no page in %q", line)
	}
	return reg
}

// form returns the action and the manifest of the registration page.
func (reg *registration) form(t *testing.T) (*url.URL, map[string]any) {
	t.Helper()
	status, body, _ := get(t, reg.page)
	action := regexp.MustCompile(`action="([^"]+)"`).FindStringSubmatch(body)
	value := regexp.MustCompile(`name="manifest" value="([^"]+)"`).FindStringSubmatch(body)
	if status != http.StatusOK || action == nil || value == nil {
		t.Fatalf("page: %d %s", status, body)
	}
	target, err := url.Parse(html.UnescapeString(action[1]))
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err := json.Unmarshal([]byte(html.UnescapeString(value[1])), &manifest); err != nil {
		t.Fatal(err)
	}
	return target, manifest
}

func TestRegisterGitHubApp(t *testing.T) {
	fc, host, g := fakeGitHubClient(t)
	reg := startRegistration(t, context.Background(), fc, host, &GitHubAccount{Login: "owner", ID: 5, Type: "User"})

	target, manifest := reg.form(t)
	state := target.Query().Get("state")
	if target.Scheme+"://"+target.Host+target.Path != "https://"+host+"/settings/apps/new" || state == "" {
		t.Errorf("form action = %s", target)
	}
	want := map[string]any{
		"name":                "devc-owner",
		"url":                 "https://" + host + "/owner",
		"hook_attributes":     map[string]any{"url": "https://" + host + "/owner", "active": false},
		"redirect_url":        reg.page + "callback",
		"public":              false,
		"default_permissions": map[string]any{"contents": "write", "pull_requests": "write", "metadata": "read"},
		"default_events":      []any{},
	}
	if !reflect.DeepEqual(manifest, want) {
		t.Errorf("manifest = %v\nwant %v", manifest, want)
	}

	pageURL, err := url.Parse(reg.page)
	if err != nil {
		t.Fatal(err)
	}
	prefix := "http://" + pageURL.Host
	for _, refused := range []string{
		reg.page + "callback?code=good&state=other",
		reg.page + "callback?state=" + url.QueryEscape(state),
		prefix + "/callback?code=good&state=" + url.QueryEscape(state),
		prefix + "/",
	} {
		if status, _, _ := get(t, refused); status == http.StatusOK || status == http.StatusSeeOther {
			t.Errorf("%s: status %d", refused, status)
		}
	}

	status, body, location := get(t, reg.page+"callback?code=good&state="+url.QueryEscape(state))
	if status != http.StatusSeeOther || location != "https://gh.example/apps/devc-owner" {
		t.Errorf("callback: %d, Location %q, %s", status, location, body)
	}
	if err := <-reg.errs; err != nil {
		t.Fatal(err)
	}
	if reg.app.ID != 42 || reg.app.PEM != "-----BEGIN RSA PRIVATE KEY-----" || reg.app.InstallURL != location {
		t.Errorf("app = %+v", reg.app)
	}
	if !reflect.DeepEqual(g.conversions, []string{"good"}) {
		t.Errorf("conversions = %v", g.conversions)
	}
}

func TestRegisterGitHubAppFails(t *testing.T) {
	fc, host, _ := fakeGitHubClient(t)
	callback := func(reg *registration, code string) (int, string) {
		t.Helper()
		target, _ := reg.form(t)
		status, body, _ := get(t, reg.page+"callback?code="+code+"&state="+url.QueryEscape(target.Query().Get("state")))
		return status, body
	}

	reg := startRegistration(t, context.Background(), fc, host, &GitHubAccount{Login: "owner", ID: 5, Type: "User"})
	if status, body := callback(reg, "expired"); status != http.StatusOK || !strings.Contains(body, "Registering the GitHub App failed: get the registered GitHub App") {
		t.Errorf("expired code: %d %s", status, body)
	}
	if err := <-reg.errs; err == nil || reg.app != nil {
		t.Errorf("expired code: %+v, %v", reg.app, err)
	}

	reg = startRegistration(t, context.Background(), fc, host, &GitHubAccount{Login: "org", ID: 6, Type: "Organization"})
	if target, _ := reg.form(t); target.Path != "/organizations/org/settings/apps/new" {
		t.Errorf("organization form action = %s", target)
	}
	if status, body := callback(reg, "good"); status != http.StatusOK || !strings.Contains(body, "was registered on owner, not org") {
		t.Errorf("other account: %d %s", status, body)
	}
	if err := <-reg.errs; err == nil || reg.app == nil || reg.app.PEM == "" {
		t.Errorf("other account: want the App with an error, got %+v, %v", reg.app, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	reg = startRegistration(t, ctx, fc, host, &GitHubAccount{Login: "owner", ID: 5, Type: "User"})
	cancel()
	if err := <-reg.errs; !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

func TestInstallURL(t *testing.T) {
	app := &GitHubApp{HTMLURL: "https://github.com/apps/devc-owner"}
	account := &GitHubAccount{Login: "owner", ID: 5}
	tests := []struct {
		host         string
		repositoryID int
		want         string
	}{
		{"github.com", 11, "https://github.com/apps/devc-owner/installations/new/permissions?suggested_target_id=5&repository_ids[]=11"},
		{"github.com", 0, "https://github.com/apps/devc-owner/installations/new/permissions?suggested_target_id=5"},
		{"ghe.example.com", 11, "https://github.com/apps/devc-owner"},
	}
	for _, tt := range tests {
		if got := installURL(tt.host, app, account, tt.repositoryID); got != tt.want {
			t.Errorf("%s, %d: got %s, want %s", tt.host, tt.repositoryID, got, tt.want)
		}
	}
}

func TestGitHubAppCheck(t *testing.T) {
	app := GitHubApp{HTMLURL: "https://gh.example/apps/devc", Permissions: map[string]string{"contents": "write", "pull_requests": "read"}}
	app.Owner.Login = "me"
	if err := app.Check("org"); err == nil || !strings.Contains(err.Error(), "was registered on me, not org") {
		t.Errorf("other account: %v", err)
	}
	if err := app.Check("ME"); err == nil || !strings.Contains(err.Error(), "lacks the permissions pull_requests: write") {
		t.Errorf("permissions: %v", err)
	}
}

func TestLookupAccount(t *testing.T) {
	fc, host, _ := fakeGitHubClient(t)
	for login, want := range map[string]GitHubAccount{
		"owner": {Login: "owner", ID: 5, Type: "User"},
		"org":   {Login: "org", ID: 6, Type: "Organization"},
	} {
		account, err := fc.LookupAccount(context.Background(), host, login)
		if err != nil || *account != want || account.Organization() != (login == "org") {
			t.Errorf("%s: %+v, %v", login, account, err)
		}
	}
	if _, err := fc.LookupAccount(context.Background(), host, "missing"); err == nil {
		t.Error("missing account: want an error")
	}
}

func TestRepositoryID(t *testing.T) {
	fc, host, _ := fakeGitHubClient(t)
	var calls [][]string
	ghOutput, ghErr := "", errors.New("gh: not logged in")
	original := runGH
	t.Cleanup(func() { runGH = original })
	runGH = func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, args)
		return []byte(ghOutput), ghErr
	}
	repositoryID := func(project string) (int, error) {
		return fc.RepositoryID(context.Background(), Forge{Kind: GitHub, Host: host, Project: project})
	}

	if id, err := repositoryID("owner/public"); id != 11 || err != nil || len(calls) != 0 {
		t.Errorf("public repository: %d, %v, gh calls %v", id, err, calls)
	}
	if _, err := repositoryID("owner/broken"); err == nil || len(calls) != 0 {
		t.Errorf("server error: %v, gh calls %v", err, calls)
	}
	if _, err := repositoryID("owner/private"); err == nil || !strings.Contains(err.Error(), "owner/private is not public and gh did not find it: gh: not logged in") {
		t.Errorf("private repository without gh: %v", err)
	}
	if want := []string{"api", "--hostname", host, "repos/owner/private", "--jq", ".id"}; len(calls) != 1 || !reflect.DeepEqual(calls[0], want) {
		t.Errorf("gh calls = %v, want %v", calls, want)
	}
	ghOutput, ghErr = "12\n", nil
	if id, err := repositoryID("owner/private"); id != 12 || err != nil {
		t.Errorf("private repository with gh: %d, %v", id, err)
	}
	ghOutput = "null\n"
	if _, err := repositoryID("owner/private"); err == nil {
		t.Error("gh without an ID: want an error")
	}
	if _, err := repositoryID("owner"); err == nil {
		t.Error("no repository: want an error")
	}
}

func TestWaitForInstallation(t *testing.T) {
	home := t.TempDir()
	keyFile := filepath.Join(home, "app.pem")
	writeKey(t, keyFile, false)
	var mu sync.Mutex
	checks := 0
	host, client := fakeForge(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/api/v3/repos/owner/repo/installation" {
			http.Error(w, "failed", http.StatusInternalServerError)
			return
		}
		if checks++; checks < 3 {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id": 7})
	})
	fc := NewClient(config.Settings{}, home, "/src/repo")
	fc.HTTP = client
	app := config.GitHub{Host: host, AppID: "1", PrivateKeyFile: keyFile}

	err := fc.WaitForInstallation(context.Background(), Forge{Kind: GitHub, Host: host, Project: "owner/repo"}, app, time.Millisecond)
	mu.Lock()
	if err != nil || checks != 3 {
		t.Errorf("got %v after %d checks", err, checks)
	}
	mu.Unlock()
	if err := fc.WaitForInstallation(context.Background(), Forge{Kind: GitHub, Host: host, Project: "owner/other"}, app, time.Millisecond); err == nil {
		t.Error("server error: want an error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := fc.WaitForInstallation(ctx, Forge{Kind: GitHub, Host: host, Project: "owner/repo"}, app, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}
