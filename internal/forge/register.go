package forge

import (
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

// IsOrganization reports whether the GitHub account is an organization,
// looking it up without authentication.
func (fc *Client) IsOrganization(ctx context.Context, host, account string) (bool, error) {
	var user struct {
		Type string `json:"type"`
	}
	if err := fc.call(ctx, http.MethodGet, githubAPI(host)+"/users/"+url.PathEscape(account), nil, nil, &user); err != nil {
		return false, fmt.Errorf("look up the GitHub account %s: %w", account, err)
	}
	return user.Type == "Organization", nil
}

// registrationURL returns the page registering a GitHub App from a manifest
// on the account.
func registrationURL(host, account string, organization bool) string {
	if organization {
		return "https://" + host + "/organizations/" + url.PathEscape(account) + "/settings/apps/new"
	}
	return "https://" + host + "/settings/apps/new"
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

// registeredPage tells whether the App was registered.
var registeredPage = template.Must(template.New("registered").Parse(`<!doctype html>
<meta charset="utf-8">
<title>devc: register a GitHub App</title>
{{if .Err}}<p>Registering the GitHub App failed: {{.Err}}</p>
{{else}}<p>Registered the GitHub App {{.App.Slug}}. <a href="{{.App.HTMLURL}}">Install it</a> on {{.Account}}, then return to the terminal.</p>
{{end}}`))

// RegisterGitHubApp registers a GitHub App on the account with GitHub's
// manifest flow. It serves a page on the loopback interface that posts the
// App's manifest to GitHub, writes the page's URL to out, and exchanges the
// code GitHub redirects the browser back with for the App and its private
// key. The page's path and the state GitHub returns are random, so other
// pages and other local users cannot complete the registration. It returns
// when the App is registered or ctx is done.
func (fc *Client) RegisterGitHubApp(ctx context.Context, host, account string, organization bool, out io.Writer) (*GitHubApp, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	path, state := "/"+rand.Text()+"/", rand.Text()
	page := "http://" + listener.Addr().String() + path
	manifest, err := githubManifest(host, account, page+"callback")
	if err != nil {
		listener.Close()
		return nil, err
	}
	action := registrationURL(host, account, organization) + "?state=" + url.QueryEscape(state)

	type result struct {
		App *GitHubApp
		Err error
	}
	codes := make(chan string)
	results := make(chan result, 1)
	done := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+path+"{$}", func(w http.ResponseWriter, r *http.Request) {
		registrationPage.Execute(w, map[string]string{"Action": action, "Manifest": string(manifest), "Account": account})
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
		registeredPage.Execute(w, map[string]any{"App": res.App, "Err": res.Err, "Account": account})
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

	if _, err := fmt.Fprintf(out, "Open %s in a browser on this host, logged in to %s, to register a GitHub App on %s\n", page, host, account); err != nil {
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
