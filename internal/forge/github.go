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
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/antevens/devc/internal/config"
)

// githubPermissions are granted to installation tokens.
var githubPermissions = map[string]string{
	"contents":      "write",
	"pull_requests": "write",
}

// githubAPI returns the REST API URL of a GitHub host.
func githubAPI(host string) string {
	if host == "github.com" {
		return "https://api.github.com"
	}
	return "https://" + host + "/api/v3"
}

// githubToken creates an installation token of the configured GitHub App,
// limited to the forge's repository and githubPermissions. It returns nil
// when no App is configured for the host.
func (fc *Client) githubToken(ctx context.Context, f Forge) (*Token, error) {
	app := fc.Settings.GitHubFor(f.Host)
	if app == nil {
		return nil, nil
	}
	installation, auth, err := fc.installation(ctx, f, *app)
	if err != nil {
		return nil, err
	}

	var created struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	_, repo, _ := strings.Cut(f.Project, "/")
	body := map[string]any{"repositories": []string{repo}, "permissions": githubPermissions}
	endpoint := fmt.Sprintf("%s/app/installations/%d/access_tokens", githubAPI(f.Host), installation.ID)
	if err := fc.call(ctx, http.MethodPost, endpoint, auth, body, &created); err != nil {
		return nil, fmt.Errorf("create token for %s: %w", f.Project, err)
	}
	return &Token{Kind: GitHub, Host: f.Host, Project: f.Project, Projects: []string{f.Project}, Token: created.Token, Expires: created.ExpiresAt}, nil
}

// CheckGitHub checks that the GitHub App is installed on the forge's
// repository with the permissions installation tokens are requested with.
func (fc *Client) CheckGitHub(ctx context.Context, f Forge, app config.GitHub) error {
	installation, _, err := fc.installation(ctx, f, app)
	if err != nil {
		return err
	}
	if missing := missingPermissions(installation.Permissions); len(missing) > 0 {
		return fmt.Errorf("GitHub App %s lacks the permissions %s on %s", app.AppID, strings.Join(missing, ", "), f.Project)
	}
	return nil
}

// missingPermissions returns the sorted "name: level" pairs of
// githubPermissions that granted lacks.
func missingPermissions(granted map[string]string) []string {
	var missing []string
	for name, level := range githubPermissions {
		if granted[name] != level {
			missing = append(missing, name+": "+level)
		}
	}
	slices.Sort(missing)
	return missing
}

// githubInstallation is a GitHub App installation.
type githubInstallation struct {
	ID          int               `json:"id"`
	Permissions map[string]string `json:"permissions"`
}

// installation returns the App's installation on the forge's repository and
// the headers authenticating as the App. When the App is not installed on
// the repository, the error names the page to install it or add the
// repository on.
func (fc *Client) installation(ctx context.Context, f Forge, app config.GitHub) (*githubInstallation, map[string]string, error) {
	auth, err := fc.appAuth(f, app)
	if err != nil {
		return nil, nil, err
	}
	var installation githubInstallation
	err = fc.call(ctx, http.MethodGet, githubAPI(f.Host)+"/repos/"+f.Project+"/installation", auth, nil, &installation)
	if hasStatus(err, http.StatusNotFound) {
		return nil, nil, fc.notInstalled(ctx, f, app, auth)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("find GitHub App %s installation on %s: %w", app.AppID, f.Project, err)
	}
	return &installation, auth, nil
}

// appAuth returns the headers authenticating as the App, for requests about
// the forge's repository.
func (fc *Client) appAuth(f Forge, app config.GitHub) (map[string]string, error) {
	owner, repo, ok := strings.Cut(f.Project, "/")
	if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
		return nil, fmt.Errorf("unexpected GitHub repository %q", f.Project)
	}
	jwt, err := appJWT(app.AppID, expandHome(app.PrivateKeyFile, fc.Home), time.Now())
	if err != nil {
		return nil, err
	}
	return map[string]string{"Authorization": "Bearer " + jwt, "X-GitHub-Api-Version": "2022-11-28"}, nil
}

// WaitForInstallation checks every interval whether the App is installed on
// the forge's repository, until it is or ctx is done.
func (fc *Client) WaitForInstallation(ctx context.Context, f Forge, app config.GitHub, interval time.Duration) error {
	for {
		auth, err := fc.appAuth(f, app)
		if err != nil {
			return err
		}
		err = fc.call(ctx, http.MethodGet, githubAPI(f.Host)+"/repos/"+f.Project+"/installation", auth, nil, nil)
		if err == nil {
			return nil
		}
		if !hasStatus(err, http.StatusNotFound) {
			return fmt.Errorf("find GitHub App %s installation on %s: %w", app.AppID, f.Project, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}

// notInstalled returns the error for an App that is not installed on the
// forge's repository: the settings page of the App's installation on the
// repository's owner, where the repository can be added, or else the App's
// page, where it can be installed.
func (fc *Client) notInstalled(ctx context.Context, f Forge, app config.GitHub, auth map[string]string) error {
	owner, _, _ := strings.Cut(f.Project, "/")
	api := githubAPI(f.Host)
	for _, accounts := range []string{"users", "orgs"} {
		var installation struct {
			HTMLURL string `json:"html_url"`
		}
		err := fc.call(ctx, http.MethodGet, api+"/"+accounts+"/"+url.PathEscape(owner)+"/installation", auth, nil, &installation)
		if err == nil {
			return fmt.Errorf("GitHub App %s is installed on %s without %s; add the repository at %s",
				app.AppID, owner, f.Project, installation.HTMLURL)
		}
		if !hasStatus(err, http.StatusNotFound) {
			return fmt.Errorf("GitHub App %s is not installed on %s; find its installation on %s: %w", app.AppID, f.Project, owner, err)
		}
	}

	var registered struct {
		HTMLURL string `json:"html_url"`
		Owner   struct {
			Login string `json:"login"`
		} `json:"owner"`
	}
	if err := fc.call(ctx, http.MethodGet, api+"/app", auth, nil, &registered); err != nil {
		return fmt.Errorf("GitHub App %s is not installed on %s; get the App: %w", app.AppID, owner, err)
	}
	if registered.Owner.Login != "" && !strings.EqualFold(registered.Owner.Login, owner) {
		return fmt.Errorf("GitHub App %s of %s is not installed on %s; install it from %s or, if it can only be installed on %s, register an App owned by %s (see devc help credential)",
			app.AppID, registered.Owner.Login, owner, registered.HTMLURL, registered.Owner.Login, owner)
	}
	return fmt.Errorf("GitHub App %s is not installed on %s; install it from %s", app.AppID, owner, registered.HTMLURL)
}

// revokeGithubToken revokes an installation token using the token. Expired
// tokens and tokens GitHub rejects are treated as revoked.
func (fc *Client) revokeGithubToken(ctx context.Context, tok *Token) error {
	if time.Now().After(tok.Expires) {
		return nil
	}
	err := fc.call(ctx, http.MethodDelete, githubAPI(tok.Host)+"/installation/token",
		map[string]string{"Authorization": "Bearer " + tok.Token}, nil, nil)
	if hasStatus(err, http.StatusUnauthorized) {
		return nil
	}
	return err
}

// appJWT returns a JSON Web Token authenticating as a GitHub App, valid from
// a minute before now for ten minutes.
func appJWT(appID, keyFile string, now time.Time) (string, error) {
	if appID == "" {
		return "", errors.New("github app_id is not set")
	}
	data, err := os.ReadFile(keyFile)
	if err != nil {
		return "", fmt.Errorf("read GitHub App private key: %w", err)
	}
	key, err := parseRSAKey(data)
	if err != nil {
		return "", fmt.Errorf("parse GitHub App private key %s: %w", keyFile, err)
	}

	encode := func(v any) (string, error) {
		data, err := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(data), err
	}
	header, err := encode(map[string]string{"alg": "RS256", "typ": "JWT"})
	if err != nil {
		return "", err
	}
	claims, err := encode(map[string]any{"iat": now.Add(-time.Minute).Unix(), "exp": now.Add(9 * time.Minute).Unix(), "iss": appID})
	if err != nil {
		return "", err
	}
	signed := header + "." + claims
	digest := sha256.Sum256([]byte(signed))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return signed + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}

// parseRSAKey parses a PEM encoded PKCS #1 or PKCS #8 RSA private key.
func parseRSAKey(data []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("no PEM data")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("not an RSA key")
	}
	return key, nil
}

// expandHome expands a leading ~/ in path.
func expandHome(path, home string) string {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		return filepath.Join(home, rest)
	}
	return path
}
