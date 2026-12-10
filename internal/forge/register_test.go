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

// fakeGitHubApps is a GitHub API registering Apps from manifests: the code
// "good" converts to an App of owner.
type fakeGitHubApps struct {
	mu          sync.Mutex
	conversions []string
}

func (g *fakeGitHubApps) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	code, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.EscapedPath(), "/api/v3/app-manifests/"), "/conversions")
	switch {
	case r.Method == http.MethodPost && ok:
		if r.Header.Get("Authorization") != "" {
			http.Error(w, "unexpected authorization", http.StatusBadRequest)
			return
		}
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
	case r.Method == http.MethodGet && r.URL.Path == "/api/v3/users/owner":
		json.NewEncoder(w).Encode(map[string]any{"login": "owner", "type": "User"})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v3/users/org":
		json.NewEncoder(w).Encode(map[string]any{"login": "org", "type": "Organization"})
	default:
		http.NotFound(w, r)
	}
}

// get returns the status and body of a GET request to the registration page.
func get(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

// startRegistration starts RegisterGitHubApp for owner and returns the URL
// of its page and the channel of its result.
func startRegistration(t *testing.T, ctx context.Context, fc *Client, host string) (string, chan error, *GitHubApp) {
	t.Helper()
	out := make(lineWriter, 1)
	errs := make(chan error, 1)
	var app GitHubApp
	go func() {
		registered, err := fc.RegisterGitHubApp(ctx, host, "owner", false, out)
		if registered != nil {
			app = *registered
		}
		errs <- err
	}()
	var line string
	select {
	case line = <-out:
	case err := <-errs:
		t.Fatalf("RegisterGitHubApp returned before printing the page: %v", err)
	}
	page := regexp.MustCompile(`http://127\.0\.0\.1:\d+/[A-Z2-7]+/`).FindString(line)
	if page == "" {
		t.Fatalf("no page in %q", line)
	}
	return page, errs, &app
}

func TestRegisterGitHubApp(t *testing.T) {
	g := &fakeGitHubApps{}
	host, client := fakeForge(t, g.ServeHTTP)
	fc := NewClient(config.Settings{}, t.TempDir(), "/src/repo")
	fc.HTTP = client
	page, errs, app := startRegistration(t, context.Background(), fc, host)

	status, body := get(t, page)
	if status != http.StatusOK {
		t.Fatalf("page: %d %s", status, body)
	}
	action := regexp.MustCompile(`action="([^"]+)"`).FindStringSubmatch(body)
	value := regexp.MustCompile(`name="manifest" value="([^"]+)"`).FindStringSubmatch(body)
	if action == nil || value == nil {
		t.Fatalf("no form in %s", body)
	}
	target, err := url.Parse(html.UnescapeString(action[1]))
	if err != nil {
		t.Fatal(err)
	}
	state := target.Query().Get("state")
	if target.Scheme+"://"+target.Host+target.Path != "https://"+host+"/settings/apps/new" || state == "" {
		t.Errorf("form action = %s", target)
	}
	var manifest map[string]any
	if err := json.Unmarshal([]byte(html.UnescapeString(value[1])), &manifest); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"name":                "devc-owner",
		"url":                 "https://" + host + "/owner",
		"hook_attributes":     map[string]any{"url": "https://" + host + "/owner", "active": false},
		"redirect_url":        page + "callback",
		"public":              false,
		"default_permissions": map[string]any{"contents": "write", "pull_requests": "write", "metadata": "read"},
		"default_events":      []any{},
	}
	if !reflect.DeepEqual(manifest, want) {
		t.Errorf("manifest = %v\nwant %v", manifest, want)
	}

	pageURL, err := url.Parse(page)
	if err != nil {
		t.Fatal(err)
	}
	prefix := "http://" + pageURL.Host
	for _, refused := range []string{
		page + "callback?code=good&state=other",
		page + "callback?state=" + url.QueryEscape(state),
		prefix + "/callback?code=good&state=" + url.QueryEscape(state),
		prefix + "/",
	} {
		if status, _ := get(t, refused); status == http.StatusOK {
			t.Errorf("%s: status %d", refused, status)
		}
	}

	status, body = get(t, page+"callback?code=good&state="+url.QueryEscape(state))
	if status != http.StatusOK || !strings.Contains(body, `Registered the GitHub App devc-owner. <a href="https://gh.example/apps/devc-owner">Install it</a>`) {
		t.Errorf("callback: %d %s", status, body)
	}
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	if app.ID != 42 || app.PEM != "-----BEGIN RSA PRIVATE KEY-----" || app.Check("Owner") != nil {
		t.Errorf("app = %+v, check: %v", app, app.Check("Owner"))
	}
	if !reflect.DeepEqual(g.conversions, []string{"good"}) {
		t.Errorf("conversions = %v", g.conversions)
	}
}

func TestRegisterGitHubAppFails(t *testing.T) {
	g := &fakeGitHubApps{}
	host, client := fakeForge(t, g.ServeHTTP)
	fc := NewClient(config.Settings{}, t.TempDir(), "/src/repo")
	fc.HTTP = client

	page, errs, _ := startRegistration(t, context.Background(), fc, host)
	_, body := get(t, page)
	action := regexp.MustCompile(`action="([^"]+)"`).FindStringSubmatch(body)
	target, err := url.Parse(html.UnescapeString(action[1]))
	if err != nil {
		t.Fatal(err)
	}
	status, body := get(t, page+"callback?code=expired&state="+url.QueryEscape(target.Query().Get("state")))
	if status != http.StatusOK || !strings.Contains(body, "Registering the GitHub App failed") {
		t.Errorf("callback: %d %s", status, body)
	}
	if err := <-errs; err == nil || !strings.Contains(err.Error(), "get the registered GitHub App") {
		t.Errorf("expired code: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	_, errs, _ = startRegistration(t, ctx, fc, host)
	cancel()
	if err := <-errs; !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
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

func TestIsOrganization(t *testing.T) {
	host, client := fakeForge(t, (&fakeGitHubApps{}).ServeHTTP)
	fc := NewClient(config.Settings{}, t.TempDir(), "/src/repo")
	fc.HTTP = client
	for account, want := range map[string]bool{"owner": false, "org": true} {
		if got, err := fc.IsOrganization(context.Background(), host, account); err != nil || got != want {
			t.Errorf("%s: %v, %v", account, got, err)
		}
	}
	if _, err := fc.IsOrganization(context.Background(), host, "missing"); err == nil {
		t.Error("missing account: want an error")
	}
	if got := registrationURL("github.com", "org", true); got != "https://github.com/organizations/org/settings/apps/new" {
		t.Errorf("organization registration URL = %s", got)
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
