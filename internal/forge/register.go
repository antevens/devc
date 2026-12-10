package forge

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// GitHubApp is a GitHub App registered by RegisterGitHubApp, with its
// private key.
type GitHubApp struct {
	ID          int               `json:"id"`
	Slug        string            `json:"slug"`
	HTMLURL     string            `json:"html_url"`
	Permissions map[string]string `json:"permissions"`
	PEM         string            `json:"pem"`
	Owner       struct {
		Login string `json:"login"`
	} `json:"owner"`
	// InstallURL is the page installing the App, see installURL.
	InstallURL string `json:"-"`
}

// Check returns an error when the App is not owned by the account or lacks
// githubPermissions.
func (a *GitHubApp) Check(account string) error {
	if !strings.EqualFold(a.Owner.Login, account) {
		return fmt.Errorf("GitHub App %s was registered on %s, not %s; register it in a browser logged in to an account that can register Apps on %s",
			a.HTMLURL, a.Owner.Login, account, account)
	}
	if missing := missingPermissions(a.Permissions); len(missing) > 0 {
		return fmt.Errorf("GitHub App %s lacks the permissions %s; set them on its settings page", a.HTMLURL, strings.Join(missing, ", "))
	}
	return nil
}

// GitHubAccount is a GitHub user or organization.
type GitHubAccount struct {
	Login string `json:"login"`
	ID    int    `json:"id"`
	Type  string `json:"type"`
}

// Organization reports whether the account is an organization.
func (a *GitHubAccount) Organization() bool {
	return a.Type == "Organization"
}

// LookupAccount returns the GitHub account, looked up without
// authentication.
func (fc *Client) LookupAccount(ctx context.Context, host, login string) (*GitHubAccount, error) {
	var account GitHubAccount
	if err := fc.call(ctx, http.MethodGet, githubAPI(host)+"/users/"+url.PathEscape(login), nil, nil, &account); err != nil {
		return nil, fmt.Errorf("look up the GitHub account %s: %w", login, err)
	}
	if account.ID == 0 {
		return nil, fmt.Errorf("GitHub returned no ID for the account %s", login)
	}
	return &account, nil
}

// runGH runs gh with args and returns its output.
var runGH = func(ctx context.Context, args ...string) ([]byte, error) {
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("gh %s: %w: %s", strings.Join(args, " "), err, bytes.TrimSpace(stderr.Bytes()))
	}
	return out, nil
}

// RepositoryID returns the ID of the forge's GitHub repository. It is looked
// up without authentication, which finds public repositories, else with gh
// when it is installed and logged in to the host.
func (fc *Client) RepositoryID(ctx context.Context, f Forge) (int, error) {
	owner, repo, ok := strings.Cut(f.Project, "/")
	if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
		return 0, fmt.Errorf("unexpected GitHub repository %q", f.Project)
	}
	path := "repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo)
	var repository struct {
		ID int `json:"id"`
	}
	err := fc.call(ctx, http.MethodGet, githubAPI(f.Host)+"/"+path, nil, nil, &repository)
	switch {
	case err == nil && repository.ID != 0:
		return repository.ID, nil
	case err == nil:
		return 0, fmt.Errorf("GitHub returned no ID for %s", f.Project)
	case !hasStatus(err, http.StatusNotFound):
		return 0, fmt.Errorf("look up %s: %w", f.Project, err)
	}
	out, err := runGH(ctx, "api", "--hostname", f.Host, path, "--jq", ".id")
	if err != nil {
		return 0, fmt.Errorf("%s is not public and gh did not find it: %w", f.Project, err)
	}
	id, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("gh printed no ID for %s: %q", f.Project, bytes.TrimSpace(out))
	}
	return id, nil
}

// registrationURL returns the page registering a GitHub App from a manifest
// on the account.
func registrationURL(host string, account *GitHubAccount) string {
	if account.Organization() {
		return "https://" + host + "/organizations/" + url.PathEscape(account.Login) + "/settings/apps/new"
	}
	return "https://" + host + "/settings/apps/new"
}

// installURL returns the page installing the App on github.com, with the
// account chosen and the repository selected, or all repositories when
// repositoryID is 0. On other hosts it returns the App's page.
func installURL(host string, app *GitHubApp, account *GitHubAccount, repositoryID int) string {
	if host != "github.com" {
		return app.HTMLURL
	}
	page := fmt.Sprintf("%s/installations/new/permissions?suggested_target_id=%d", app.HTMLURL, account.ID)
	if repositoryID != 0 {
		page += fmt.Sprintf("&repository_ids[]=%d", repositoryID)
	}
	return page
}

// githubManifest returns the manifest of a GitHub App on the account for
// installation tokens: only installable on the account, without webhook,
// with githubPermissions and the metadata permission GitHub adds to them.
// GitHub redirects the browser to redirect once the App is registered.
func githubManifest(host, account, redirect string) ([]byte, error) {
	homepage := "https://" + host + "/" + url.PathEscape(account)
	permissions := map[string]string{"metadata": "read"}
	maps.Copy(permissions, githubPermissions)
	return json.Marshal(map[string]any{
		"name":                "devc-" + account,
		"url":                 homepage,
		"hook_attributes":     map[string]any{"url": homepage, "active": false},
		"redirect_url":        redirect,
		"public":              false,
		"default_permissions": permissions,
		"default_events":      []string{},
	})
}

// registrationPage posts the manifest to GitHub.
var registrationPage = template.Must(template.New("registration").Parse(`<!doctype html>
<meta charset="utf-8">
<title>devc: register a GitHub App</title>
<form method="post" action="{{.Action}}">
<input type="hidden" name="manifest" value="{{.Manifest}}">
<p>Register a GitHub App for devc's repository tokens on {{.Account}}.</p>
<button>Continue on GitHub</button>
</form>
<script>document.forms[0].submit()</script>
`))

// failedPage shows why the registration failed.
var failedPage = template.Must(template.New("failed").Parse(`<!doctype html>
<meta charset="utf-8">
<title>devc: register a GitHub App</title>
<p>Registering the GitHub App failed: {{.}}</p>
`))

// RegisterGitHubApp registers a GitHub App on the account with GitHub's
// manifest flow. It serves a page on the loopback interface that posts the
// App's manifest to GitHub, writes the page's URL to out, and exchanges the
// code GitHub redirects the browser back with for the App and its private
// key. The browser is then redirected to the App's install URL, with the
// repository of repositoryID selected when it is not 0. The page's path and
// the state GitHub returns are random, so other pages and other local users
// cannot complete the registration. It returns when the App is registered
// or ctx is done. An App that fails its Check is returned with the error,
// so that its private key can be kept.
func (fc *Client) RegisterGitHubApp(ctx context.Context, host string, account *GitHubAccount, repositoryID int, out io.Writer) (*GitHubApp, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	path, state := "/"+rand.Text()+"/", rand.Text()
	page := "http://" + listener.Addr().String() + path
	manifest, err := githubManifest(host, account.Login, page+"callback")
	if err != nil {
		listener.Close()
		return nil, err
	}
	action := registrationURL(host, account) + "?state=" + url.QueryEscape(state)

	type result struct {
		app *GitHubApp
		err error
	}
	codes := make(chan string)
	results := make(chan result, 1)
	done := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+path+"{$}", func(w http.ResponseWriter, r *http.Request) {
		registrationPage.Execute(w, map[string]string{"Action": action, "Manifest": string(manifest), "Account": account.Login})
	})
	mux.HandleFunc("GET "+path+"callback", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("state") != state || query.Get("code") == "" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		select {
		case codes <- query.Get("code"):
		case <-done:
			http.Error(w, "the registration is over", http.StatusGone)
			return
		case <-r.Context().Done():
			return
		}
		res := <-results
		if res.err != nil {
			failedPage.Execute(w, res.err)
			return
		}
		http.Redirect(w, r, res.app.InstallURL, http.StatusSeeOther)
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	defer func() {
		close(done)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(ctx)
	}()

	if _, err := fmt.Fprintf(out, "Open %s in a browser on this host, logged in to %s, to register a GitHub App on %s\n", page, host, account.Login); err != nil {
		return nil, err
	}
	var code string
	select {
	case code = <-codes:
	case err := <-served:
		return nil, fmt.Errorf("serve the GitHub App registration page: %w", err)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	app, err := fc.convertManifest(ctx, host, code)
	if err == nil {
		app.InstallURL = installURL(host, app, account, repositoryID)
		err = app.Check(account.Login)
	}
	results <- result{app, err}
	return app, err
}

// convertManifest exchanges the code of a GitHub App manifest registration
// for the App and its private key.
func (fc *Client) convertManifest(ctx context.Context, host, code string) (*GitHubApp, error) {
	var app GitHubApp
	if err := fc.call(ctx, http.MethodPost, githubAPI(host)+"/app-manifests/"+url.PathEscape(code)+"/conversions", nil, nil, &app); err != nil {
		return nil, fmt.Errorf("get the registered GitHub App: %w", err)
	}
	if app.ID == 0 || app.PEM == "" {
		return nil, errors.New("GitHub returned no App ID or private key for the registered App")
	}
	return &app, nil
}
