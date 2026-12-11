package forge

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antevens/devc/internal/config"
)

// fakeForge serves a forge API over TLS and returns its host and a client
// trusting it.
func fakeForge(t *testing.T, handler http.HandlerFunc) (string, *http.Client) {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "https://"), srv.Client()
}

func writeKey(t *testing.T, path string, pkcs8 bool) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	block := &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}
	if pkcs8 {
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		block = &pem.Block{Type: "PRIVATE KEY", Bytes: der}
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	return key
}

func TestAppJWT(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "app.pem")
	key := writeKey(t, keyFile, false)

	now := time.Unix(1_800_000_000, 0)
	jwt, err := appJWT("42", keyFile, now)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt has %d parts", len(parts))
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digest[:], signature); err != nil {
		t.Errorf("signature: %v", err)
	}
	claimsJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims struct {
		Iat, Exp int64
		Iss      string
	}
	if err := json.Unmarshal(claimsJSON, &claims); err != nil {
		t.Fatal(err)
	}
	if claims.Iss != "42" || claims.Iat != now.Unix()-60 || claims.Exp != now.Unix()+540 {
		t.Errorf("claims = %+v", claims)
	}
}

// fakeGitlab is a GitLab API serving fine-grained personal access tokens,
// created with the credential "admin", for the projects in its projects.
type fakeGitlab struct {
	mu       sync.Mutex
	projects map[string]int
	created  []map[string]any
	inactive map[string]bool
	revoked  []string
	// userStatus and createStatus fail the requests when set.
	userStatus, createStatus int
	// extra is a permission reported for created tokens besides the
	// requested ones.
	extra string
	// scopes are reported for the credential "admin", api when nil.
	scopes []string
	// mergeRequests are the merge requests of group/repo, and mrQueries the
	// queries listing them.
	mergeRequests []map[string]any
	mrQueries     []url.Values
}

func (g *fakeGitlab) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	admin := r.Header.Get("PRIVATE-TOKEN") == "admin"
	path := r.URL.EscapedPath()
	switch {
	case r.Method == http.MethodGet && path == "/api/v4/user":
		if g.userStatus != 0 {
			http.Error(w, "failed", g.userStatus)
			return
		}
		if g.inactive[r.Header.Get("PRIVATE-TOKEN")] {
			http.Error(w, "invalid token", http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"username": "me"})
	case r.Method == http.MethodGet && path == "/api/v4/personal_access_tokens/self":
		if !admin {
			http.Error(w, "invalid token", http.StatusUnauthorized)
			return
		}
		scopes := g.scopes
		if scopes == nil {
			scopes = []string{"api"}
		}
		json.NewEncoder(w).Encode(map[string]any{"id": 1, "scopes": scopes, "active": true})
	case r.Method == http.MethodGet && path == "/api/v4/projects/group%2Frepo/merge_requests" && !admin:
		g.mrQueries = append(g.mrQueries, r.URL.Query())
		json.NewEncoder(w).Encode(g.mergeRequests)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/v4/projects/group%2Frepo/merge_requests/") && !admin:
		for _, mr := range g.mergeRequests {
			if fmt.Sprint(mr["iid"]) == strings.TrimPrefix(path, "/api/v4/projects/group%2Frepo/merge_requests/") {
				json.NewEncoder(w).Encode(mr)
				return
			}
		}
		http.Error(w, "404 Not found", http.StatusNotFound)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/v4/projects/") && admin:
		id, ok := g.projects[r.URL.Path[len("/api/v4/projects/"):]]
		if !ok {
			http.Error(w, "404 Project Not Found", http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id": id})
	case r.Method == http.MethodPost && path == "/api/v4/user/personal_access_tokens":
		if !admin {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if g.createStatus != 0 {
			http.Error(w, "failed", g.createStatus)
			return
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		g.created = append(g.created, body)
		// Two sessions renewing at once would both create a token.
		time.Sleep(20 * time.Millisecond)
		json.NewEncoder(w).Encode(map[string]any{
			"id": len(g.created), "token": fmt.Sprintf("glpat-%d", len(g.created)),
			"expires_at": body["expires_at"], "granular_scopes": g.report(body["granular_scopes"]),
		})
	case r.Method == http.MethodDelete && admin:
		g.revoked = append(g.revoked, path)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, r.Method+" "+r.URL.Path, http.StatusNotFound)
	}
}

// report returns requested granular scopes as GitLab reports them, one for
// each project of a scope on selected memberships.
func (g *fakeGitlab) report(requested any) []map[string]any {
	var reported []map[string]any
	scopes, _ := requested.([]any)
	for _, s := range scopes {
		scope := s.(map[string]any)
		permissions := scope["permissions"].([]any)
		if g.extra != "" {
			permissions = append(slices.Clone(permissions), g.extra)
		}
		ids, _ := scope["project_ids"].([]any)
		if len(ids) == 0 {
			reported = append(reported, map[string]any{"access": scope["access"], "permissions": permissions, "project_id": nil, "group_id": nil})
		}
		for _, id := range ids {
			reported = append(reported, map[string]any{"access": scope["access"], "permissions": permissions, "project_id": id, "group_id": nil})
		}
	}
	return reported
}

func (g *fakeGitlab) set(fn func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	fn()
}

// requests returns the create requests and the paths of the revoked tokens.
func (g *fakeGitlab) requests() ([]map[string]any, []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.created), slices.Clone(g.revoked)
}

// gitlabClient returns a client for group/repo on a fake GitLab, with the
// projects patterns configured and its tokens cached in a temporary state
// directory.
func gitlabClient(t *testing.T, projects ...string) (*Client, Forge, *fakeGitlab) {
	t.Helper()
	g := &fakeGitlab{projects: map[string]int{"group/repo": 10, "group/lib": 11, "other/lib": 12}, inactive: map[string]bool{}}
	host, client := fakeForge(t, g.ServeHTTP)
	home := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	fc := NewClient(config.Settings{GitLab: []config.GitLab{{Host: host, TokenCommand: "echo admin", Projects: projects}}}, home, "/src/repo")
	fc.HTTP = client
	return fc, Forge{Kind: GitLab, Host: host, Project: "group/repo"}, g
}

// projectIDs returns the project IDs of a token creation request's scope on
// selected memberships.
func projectIDs(t *testing.T, body map[string]any) []any {
	t.Helper()
	for _, s := range body["granular_scopes"].([]any) {
		if scope := s.(map[string]any); scope["access"] == "selected_memberships" {
			return scope["project_ids"].([]any)
		}
	}
	t.Fatalf("no selected_memberships scope in %v", body)
	return nil
}

// ignore discards the descriptions of tokens created or revoked.
func ignore(string) {}

// tokenOf returns the token tokens gets for f, and its error.
func tokenOf(t *testing.T, fc *Client, f Forge) (string, error) {
	t.Helper()
	tokens, err := fc.tokens(context.Background(), []Forge{f}, ignore)
	if len(tokens) != 1 {
		t.Fatalf("got %d tokens, %v", len(tokens), err)
	}
	return tokens[0].Token, err
}

func TestGitlabToken(t *testing.T) {
	fc, f, g := gitlabClient(t)
	ctx := context.Background()

	if tok, err := tokenOf(t, fc, f); tok != "glpat-1" || err != nil {
		t.Fatalf("first token: %s, %v", tok, err)
	}
	created, _ := g.requests()
	if tok, err := tokenOf(t, fc, f); tok != "glpat-1" || err != nil || len(created) != 1 {
		t.Fatalf("cached token: %s, %v, %d created", tok, err, len(created))
	}
	body := created[0]
	expiresAt := time.Now().UTC().Add(gitlabLifetime).Format(time.DateOnly)
	if !strings.HasPrefix(body["name"].(string), "devc ") || body["expires_at"] != expiresAt || body["scopes"] != nil {
		t.Errorf("token request = %v", body)
	}
	scopes, err := json.Marshal(body["granular_scopes"])
	if err != nil {
		t.Fatal(err)
	}
	wantScopes, err := json.Marshal(gitlabScopes([]int{10}))
	if err != nil {
		t.Fatal(err)
	}
	if string(scopes) != string(wantScopes) {
		t.Errorf("granular scopes = %s, want %s", scopes, wantScopes)
	}
	for _, p := range []string{"approve_merge_request", "merge_merge_request", "run_job", "read_personal_access_token"} {
		if strings.Contains(string(scopes), `"`+p+`"`) {
			t.Errorf("token requested with %s", p)
		}
	}
	if want, _ := time.Parse(time.DateOnly, expiresAt); !fc.Cached(f).Expires.Equal(want) {
		t.Errorf("expires %v, want %v", fc.Cached(f).Expires, want)
	}

	// A token GitLab rejects is replaced and kept until revokeRetired.
	g.set(func() { g.inactive["glpat-1"] = true })
	if tok, err := tokenOf(t, fc, f); tok != "glpat-2" || err != nil {
		t.Fatalf("replaced token: %s, %v", tok, err)
	}
	if _, revoked := g.requests(); len(revoked) != 0 {
		t.Errorf("revoked %v before the new token was installed", revoked)
	}
	if err := fc.revokeRetired(ctx, f, ignore); err != nil {
		t.Fatal(err)
	}
	if _, revoked := g.requests(); !reflect.DeepEqual(revoked, []string{"/api/v4/personal_access_tokens/1"}) {
		t.Errorf("revoked = %v", revoked)
	}

	// Failing checks keep the token.
	g.set(func() { g.userStatus = http.StatusBadGateway })
	tok, err := tokenOf(t, fc, f)
	if created, _ := g.requests(); tok != "glpat-2" || err == nil || len(created) != 2 {
		t.Errorf("failed check: %s, %v, %d created", tok, err, len(created))
	}
	g.set(func() { g.userStatus = 0 })

	if err := fc.RevokeAll(ctx, ignore); err != nil {
		t.Fatal(err)
	}
	if fc.Cached(f) != nil {
		t.Error("token still cached after RevokeAll")
	}
	if _, revoked := g.requests(); len(revoked) != 2 || revoked[1] != "/api/v4/personal_access_tokens/2" {
		t.Errorf("revoked = %v", revoked)
	}
}

func TestGitlabTokenSubmodules(t *testing.T) {
	fc, f, g := gitlabClient(t, "group/*")
	ctx := context.Background()
	f.Submodules = []string{"group/gone", "group/lib", "other/lib"}

	// other/lib is not configured, group/gone cannot be looked up.
	tokens, err := fc.tokens(ctx, []Forge{f}, ignore)
	if len(tokens) != 1 || tokens[0].Token != "glpat-1" || err == nil || !strings.Contains(err.Error(), "group/gone") {
		t.Fatalf("tokens = %v, %v", tokens, err)
	}
	created, _ := g.requests()
	if ids := projectIDs(t, created[0]); !reflect.DeepEqual(ids, []any{float64(10), float64(11)}) {
		t.Errorf("project IDs = %v", ids)
	}
	if got := fc.Cached(f).Projects; !reflect.DeepEqual(got, []string{"group/repo", "group/gone", "group/lib"}) {
		t.Errorf("cached projects = %v", got)
	}

	// The same projects reuse the token, others replace it.
	if tok, err := tokenOf(t, fc, f); tok != "glpat-1" || err != nil {
		t.Errorf("same projects: %s, %v", tok, err)
	}
	f.Submodules = []string{"group/lib"}
	if tok, err := tokenOf(t, fc, f); tok != "glpat-2" || err != nil {
		t.Errorf("other projects: %s, %v", tok, err)
	}

	// A project the settings do not allow gets no token, and its cached
	// token is not used.
	fc.Settings.GitLab[0].Projects = []string{"other/*"}
	if tokens, err := fc.tokens(ctx, []Forge{f}, ignore); len(tokens) != 0 || err == nil {
		t.Errorf("project not allowed: %v, %v", tokens, err)
	}
	if created, _ := g.requests(); len(created) != 2 {
		t.Errorf("created %d tokens", len(created))
	}
}

func TestGitlabTokenSubmodulesWithoutProjects(t *testing.T) {
	fc, f, g := gitlabClient(t)
	f.Submodules = []string{"group/lib", "other/lib"}
	if _, err := tokenOf(t, fc, f); err != nil {
		t.Fatal(err)
	}
	created, _ := g.requests()
	if ids := projectIDs(t, created[0]); !reflect.DeepEqual(ids, []any{float64(10), float64(11), float64(12)}) {
		t.Errorf("project IDs = %v", ids)
	}
}

func TestTokenNotices(t *testing.T) {
	fc, f, g := gitlabClient(t)
	ctx := context.Background()
	f.Submodules = []string{"group/lib"}
	var got []string
	notify := func(msg string) { got = append(got, msg) }

	for range 2 {
		if _, err := fc.tokens(ctx, []Forge{f}, notify); err != nil {
			t.Fatal(err)
		}
	}
	expires := expiry(fc.Cached(f).Expires)
	g.set(func() { g.inactive["glpat-1"] = true })
	if _, err := fc.tokens(ctx, []Forge{f}, notify); err != nil {
		t.Fatal(err)
	}
	if err := fc.revokeRetired(ctx, f, notify); err != nil {
		t.Fatal(err)
	}
	if err := fc.RevokeAll(ctx, notify); err != nil {
		t.Fatal(err)
	}

	// Expired tokens are forgotten without a notice.
	expired := cache{Token: Token{Kind: GitLab, Host: f.Host, Project: f.Project, Personal: true, ID: 9, Token: "glpat-9", Expires: time.Now().Add(-time.Hour)}}
	if err := fc.save(fc.file(f), &expired); err != nil {
		t.Fatal(err)
	}
	if err := fc.RevokeAll(ctx, notify); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"created " + f.Host + " token 1 for group/repo, group/lib, expiring " + expires,
		"created " + f.Host + " token 2 for group/repo, group/lib, expiring " + expires + ", replacing the previous token, which GitLab rejects",
		"revoked " + f.Host + " token 1 for group/repo, group/lib",
		"revoked " + f.Host + " token 2 for group/repo, group/lib",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("notices:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestStale(t *testing.T) {
	fc, f, _ := gitlabClient(t)
	ctx := context.Background()
	fresh := time.Now().Add(gitlabLifetime)
	soon := time.Now().Add(time.Hour)
	tests := []struct {
		tok  Token
		want string
	}{
		{Token{Kind: GitLab, Host: f.Host, Project: f.Project, Personal: true, Token: "glpat-x", Expires: fresh}, ""},
		{Token{Kind: GitLab, Host: f.Host, Project: f.Project, Projects: []string{f.Project, "group/lib"}, Personal: true, Expires: fresh}, "covers other repositories"},
		{Token{Kind: GitLab, Host: f.Host, Project: f.Project, Token: "glpat-x", Expires: fresh}, "is a GitLab project access token"},
		{Token{Kind: GitLab, Host: f.Host, Project: f.Project, Personal: true, Token: "glpat-x", Expires: soon}, "expires " + expiry(soon)},
	}
	for _, tt := range tests {
		if got, err := fc.stale(ctx, &tt.tok, []string{f.Project}); got != tt.want || err != nil {
			t.Errorf("%+v: got %q, %v, want %q", tt.tok, got, err, tt.want)
		}
	}
}

func TestGitlabTokenUnexpectedGrant(t *testing.T) {
	fc, f, g := gitlabClient(t)
	g.set(func() { g.extra = "merge_merge_request" })
	if tokens, err := fc.tokens(context.Background(), []Forge{f}, ignore); len(tokens) != 0 || err == nil {
		t.Fatalf("tokens = %v, %v", tokens, err)
	}
	if _, revoked := g.requests(); !reflect.DeepEqual(revoked, []string{"/api/v4/personal_access_tokens/1"}) {
		t.Errorf("revoked = %v", revoked)
	}
	if fc.Cached(f) != nil {
		t.Error("token with other permissions cached")
	}
}

func TestGrantsRequested(t *testing.T) {
	requested := gitlabScopes([]int{10, 11})
	var reported []scopeGrant
	for _, s := range requested {
		if len(s.ProjectIDs) == 0 {
			reported = append(reported, scopeGrant{Access: s.Access, Permissions: s.Permissions})
		}
		for _, id := range s.ProjectIDs {
			reported = append(reported, scopeGrant{Access: s.Access, Permissions: s.Permissions, ProjectID: id})
		}
	}
	if !grantsRequested(requested, reported) {
		t.Error("reported scopes not accepted")
	}
	if grantsRequested(requested, nil) {
		t.Error("no reported scopes accepted")
	}
	if grantsRequested(requested, append(slices.Clone(reported), scopeGrant{Access: "selected_memberships", Permissions: []string{"read_project"}, GroupID: 3})) {
		t.Error("extra group accepted")
	}
	if grantsRequested(requested, reported[1:]) {
		t.Error("missing project accepted")
	}
}

func TestGitlabTokenReplacesProjectAccessToken(t *testing.T) {
	fc, f, g := gitlabClient(t)
	ctx := context.Background()
	legacy := cache{Token: Token{Kind: GitLab, Host: f.Host, Project: f.Project, ID: 5, Token: "glpat-old", Expires: time.Now().Add(20 * 24 * time.Hour)}}
	if err := fc.save(fc.file(f), &legacy); err != nil {
		t.Fatal(err)
	}
	if tok, err := tokenOf(t, fc, f); tok != "glpat-1" || err != nil {
		t.Fatalf("token: %s, %v", tok, err)
	}
	if err := fc.revokeRetired(ctx, f, ignore); err != nil {
		t.Fatal(err)
	}
	if _, revoked := g.requests(); !reflect.DeepEqual(revoked, []string{"/api/v4/projects/group%2Frepo/access_tokens/5"}) {
		t.Errorf("revoked = %v", revoked)
	}
}

func TestGitlabTokenRenewFails(t *testing.T) {
	fc, f, g := gitlabClient(t)
	if _, err := tokenOf(t, fc, f); err != nil {
		t.Fatal(err)
	}

	// Due for renewal but valid: kept when creating its replacement fails.
	c, err := fc.load(fc.file(f))
	if err != nil {
		t.Fatal(err)
	}
	c.Expires = time.Now().Add(renewBefore[GitLab] / 2)
	if err := fc.save(fc.file(f), c); err != nil {
		t.Fatal(err)
	}
	g.set(func() { g.createStatus = http.StatusInternalServerError })
	if tok, err := tokenOf(t, fc, f); tok != "glpat-1" || err == nil {
		t.Errorf("failed renewal: %s, %v", tok, err)
	}

	// Expired: no token.
	c.Expires = time.Now().Add(-time.Minute)
	if err := fc.save(fc.file(f), c); err != nil {
		t.Fatal(err)
	}
	if tokens, err := fc.tokens(context.Background(), []Forge{f}, ignore); len(tokens) != 0 || err == nil {
		t.Errorf("expired: %v, %v", tokens, err)
	}
	if loaded, err := fc.load(fc.file(f)); err != nil || loaded.Token.Token != "glpat-1" || len(loaded.Retired) != 0 {
		t.Errorf("cache changed by failed renewals: %+v, %v", loaded, err)
	}
}

func TestGitlabTokenConcurrent(t *testing.T) {
	fc, f, g := gitlabClient(t)
	var wg sync.WaitGroup
	got := make([]string, 4)
	for i := range got {
		wg.Go(func() {
			// Each devc process has its own client.
			c := NewClient(fc.Settings, fc.Home, "/src/repo")
			c.HTTP = fc.HTTP
			unlock, err := c.lock()
			if err != nil {
				t.Error(err)
				return
			}
			defer unlock()
			if tok, err := c.get(context.Background(), f, []string{f.Project}, ignore); err != nil {
				t.Error(err)
			} else {
				got[i] = tok.Token
			}
		})
	}
	wg.Wait()
	if created, _ := g.requests(); len(created) != 1 || !reflect.DeepEqual(got, []string{"glpat-1", "glpat-1", "glpat-1", "glpat-1"}) {
		t.Errorf("created %d tokens, got %v", len(created), got)
	}
}

func TestRevokeAllCacheFormat(t *testing.T) {
	fc, f, g := gitlabClient(t)
	// Cache files without retired tokens.
	data := fmt.Sprintf(`{"kind":"gitlab","host":%q,"project":"group/repo","id":5,"token":"glpat-5","expires":%q}`,
		f.Host, time.Now().Add(gitlabLifetime).Format(time.RFC3339))
	if err := os.MkdirAll(fc.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fc.file(f), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if tok := fc.Cached(f); tok == nil || tok.Token != "glpat-5" || tok.ID != 5 {
		t.Fatalf("cached = %+v", tok)
	}
	if err := fc.RevokeAll(context.Background(), ignore); err != nil {
		t.Fatal(err)
	}
	if _, revoked := g.requests(); !reflect.DeepEqual(revoked, []string{"/api/v4/projects/group%2Frepo/access_tokens/5"}) {
		t.Errorf("revoked = %v", revoked)
	}
	if entries, _ := filepath.Glob(filepath.Join(fc.Dir, "*.json")); len(entries) != 0 {
		t.Errorf("left %v", entries)
	}
}

func TestGithubToken(t *testing.T) {
	home := t.TempDir()
	keyFile := filepath.Join(home, "app.pem")
	writeKey(t, keyFile, true)

	var request map[string]any
	expires := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	host, client := fakeForge(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ey") {
			http.Error(w, "no jwt", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v3/repos/owner/repo/installation":
			json.NewEncoder(w).Encode(map[string]any{"id": 7})
		case "/api/v3/app/installations/7/access_tokens":
			json.NewDecoder(r.Body).Decode(&request)
			json.NewEncoder(w).Encode(map[string]any{"token": "ghs_x", "expires_at": expires})
		default:
			http.NotFound(w, r)
		}
	})

	fc := NewClient(config.Settings{GitHub: []config.GitHub{{Host: host, AppID: "1", PrivateKeyFile: keyFile}}}, home, "/src/repo")
	fc.HTTP = client
	tok, err := fc.githubToken(context.Background(), Forge{Kind: GitHub, Host: host, Project: "owner/repo"})
	if err != nil {
		t.Fatal(err)
	}
	if tok.Token != "ghs_x" || !tok.Expires.Equal(expires) {
		t.Errorf("token = %+v", tok)
	}
	want := map[string]any{
		"repositories": []any{"repo"},
		"permissions":  map[string]any{"contents": "write", "pull_requests": "write"},
	}
	if !reflect.DeepEqual(request, want) {
		t.Errorf("token request = %v, want %v", request, want)
	}

	if tok, err := fc.githubToken(context.Background(), Forge{Kind: GitHub, Host: "github.com", Project: "owner/repo"}); tok != nil || err != nil {
		t.Errorf("unconfigured host: %v, %v", tok, err)
	}
}

func TestCheckGitLab(t *testing.T) {
	fc, f, g := gitlabClient(t)
	fc.Settings = config.Settings{}
	c := config.GitLab{Host: f.Host, TokenCommand: "echo admin"}
	if err := fc.CheckGitLab(context.Background(), f, c); err != nil {
		t.Fatal(err)
	}

	missing := f
	missing.Project = "group/missing"
	tests := []struct {
		name    string
		f       Forge
		command string
		scopes  []string
		want    string
	}{
		{"failing command", f, "exit 3", nil, "exit status 3"},
		{"no output", f, "true", nil, "printed nothing"},
		{"rejected token", f, "echo other", nil, "401 Unauthorized"},
		{"scope", f, "echo admin", []string{"read_api", "write_repository"}, "lacks the api scope, it has read_api, write_repository"},
		{"project", missing, "echo admin", nil, "look up group/missing"},
	}
	for _, tt := range tests {
		g.set(func() { g.scopes = tt.scopes })
		c := config.GitLab{Host: f.Host, TokenCommand: tt.command}
		if err := fc.CheckGitLab(context.Background(), tt.f, c); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: got %v, want an error containing %q", tt.name, err, tt.want)
		}
	}
	if created, _ := g.requests(); len(created) != 0 {
		t.Errorf("checks created tokens: %v", created)
	}
}

func TestCheckGitHub(t *testing.T) {
	home := t.TempDir()
	keyFile := filepath.Join(home, "app.pem")
	writeKey(t, keyFile, false)

	// The App of solo is installed on owner, on two of its repositories, and
	// on the organization org.
	permissions := map[string]map[string]string{
		"owner/repo":     {"contents": "write", "pull_requests": "write", "metadata": "read"},
		"owner/readonly": {"contents": "read", "metadata": "read"},
	}
	accounts := map[string]string{
		"users/owner": "https://gh.example/settings/installations/7",
		"orgs/org":    "https://gh.example/organizations/org/settings/installations/8",
	}
	host, client := fakeForge(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ey") || r.Method != http.MethodGet {
			http.Error(w, "no jwt", http.StatusUnauthorized)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/api/v3/")
		if path == "app" {
			json.NewEncoder(w).Encode(map[string]any{"id": 1, "slug": "devc-solo", "html_url": "https://gh.example/apps/devc-solo", "owner": map[string]any{"login": "Solo"}})
			return
		}
		account, ok := strings.CutSuffix(path, "/installation")
		if !ok {
			http.NotFound(w, r)
			return
		}
		if account == "users/broken" {
			http.Error(w, "failed", http.StatusInternalServerError)
			return
		}
		if p, found := permissions[strings.TrimPrefix(account, "repos/")]; found {
			json.NewEncoder(w).Encode(map[string]any{"id": 7, "permissions": p})
			return
		}
		if url, found := accounts[account]; found {
			json.NewEncoder(w).Encode(map[string]any{"id": 7, "html_url": url})
			return
		}
		http.NotFound(w, r)
	})
	fc := NewClient(config.Settings{}, home, "/src/repo")
	fc.HTTP = client
	app := config.GitHub{Host: host, AppID: "1", PrivateKeyFile: keyFile}

	if err := fc.CheckGitHub(context.Background(), Forge{Kind: GitHub, Host: host, Project: "owner/repo"}, app); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		project string
		app     config.GitHub
		want    string
	}{
		{"owner/readonly", app, "lacks the permissions contents: write, pull_requests: write on owner/readonly"},
		{"owner/other", app, "GitHub App 1 is installed on owner without owner/other; add the repository at https://gh.example/settings/installations/7"},
		{"org/other", app, "GitHub App 1 is installed on org without org/other; add the repository at https://gh.example/organizations/org/settings/installations/8"},
		{"solo/repo", app, "GitHub App 1 is not installed on solo; install it from https://gh.example/apps/devc-solo"},
		{"stranger/repo", app, "GitHub App 1 of Solo is not installed on stranger; install it from https://gh.example/apps/devc-solo if it may be installed on other accounts. An App only installable on Solo cannot be, and devc uses one GitHub App per host"},
		{"broken/repo", app, "find its installation on broken: GET"},
		{"owner/repo", config.GitHub{Host: host, AppID: "1", PrivateKeyFile: filepath.Join(home, "missing.pem")}, "read GitHub App private key"},
		{"group/sub/repo", app, "unexpected GitHub repository"},
	}
	for _, tt := range tests {
		err := fc.CheckGitHub(context.Background(), Forge{Kind: GitHub, Host: host, Project: tt.project}, tt.app)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: got %v, want an error containing %q", tt.project, err, tt.want)
		}
	}

	fc.Settings = config.Settings{GitHub: []config.GitHub{app}}
	_, err := fc.githubToken(context.Background(), Forge{Kind: GitHub, Host: host, Project: "solo/repo"})
	if err == nil || !strings.Contains(err.Error(), "install it from https://gh.example/apps/devc-solo") {
		t.Errorf("token for a repository without the App: %v", err)
	}
}
