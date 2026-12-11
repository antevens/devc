package forge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/antevens/devc/internal/config"
)

// gitlabLifetime is how long fine-grained personal access tokens are created
// for. GitLab expires them at the start of their expiry date, in UTC.
const gitlabLifetime = 7 * 24 * time.Hour

// gitlabProjectPermissions are granted on the token's projects: clone and
// push, commits, branches, tags and releases, merge requests and issues,
// pipelines and jobs. Approving and merging merge requests, playing and
// retrying jobs, deleting and changing settings are not granted.
var gitlabProjectPermissions = []string{
	"create_branch",
	"create_commit",
	"create_merge_request",
	"create_pipeline",
	"create_work_item",
	"download_code",
	"push_code",
	"read_approval_rule",
	"read_branch",
	"read_commit",
	"read_job",
	"read_job_artifact",
	"read_label",
	"read_member",
	"read_merge_request",
	"read_merge_request_approval_rule",
	"read_pipeline",
	"read_project",
	"read_release",
	"read_repository",
	"read_repository_tag",
	"read_work_item",
	"update_job",
	"update_merge_request",
	"update_pipeline",
	"update_work_item",
}

// gitlabUserPermissions let the token read its own user, which glab and
// devc's token check use.
var gitlabUserPermissions = []string{"read_user"}

// gitlabInstancePermissions let the token look users up by username, as
// glab does for reviewers and assignees, and read the GitLab version.
var gitlabInstancePermissions = []string{"read_metadata", "read_user"}

// scopeRequest is a granular scope of a token creation request.
type scopeRequest struct {
	Access      string   `json:"access"`
	Permissions []string `json:"permissions"`
	ProjectIDs  []int    `json:"project_ids,omitempty"`
}

// scopeGrant is a granular scope GitLab reports for a token. A scope on
// selected memberships names its project or group.
type scopeGrant struct {
	Access      string   `json:"access"`
	Permissions []string `json:"permissions"`
	ProjectID   int      `json:"project_id"`
	GroupID     int      `json:"group_id"`
	ProjectIDs  []int    `json:"project_ids"`
	GroupIDs    []int    `json:"group_ids"`
}

// gitlabScopes returns the granular scopes of a token for the projects with
// the IDs.
func gitlabScopes(ids []int) []scopeRequest {
	return []scopeRequest{
		{Access: "selected_memberships", Permissions: gitlabProjectPermissions, ProjectIDs: ids},
		{Access: "user", Permissions: gitlabUserPermissions},
		{Access: "instance", Permissions: gitlabInstancePermissions},
	}
}

// grantSet returns one "access project group permission" line for each
// permission a scope grants on each project or group it names.
func grantSet(scopes []scopeGrant) []string {
	var set []string
	for _, s := range scopes {
		type target struct{ project, group int }
		var targets []target
		for _, id := range s.ProjectIDs {
			targets = append(targets, target{project: id})
		}
		for _, id := range s.GroupIDs {
			targets = append(targets, target{group: id})
		}
		if s.ProjectID != 0 || s.GroupID != 0 {
			targets = append(targets, target{s.ProjectID, s.GroupID})
		}
		if len(targets) == 0 {
			targets = []target{{}}
		}
		for _, t := range targets {
			for _, p := range s.Permissions {
				set = append(set, fmt.Sprintf("%s %d %d %s", s.Access, t.project, t.group, p))
			}
		}
	}
	slices.Sort(set)
	return slices.Compact(set)
}

// grantsRequested reports whether GitLab reports exactly the requested
// scopes for a token.
func grantsRequested(requested []scopeRequest, reported []scopeGrant) bool {
	var want []scopeGrant
	for _, s := range requested {
		want = append(want, scopeGrant{Access: s.Access, Permissions: s.Permissions, ProjectIDs: s.ProjectIDs})
	}
	return slices.Equal(grantSet(want), grantSet(reported))
}

// gitlabAPI returns the REST API URL of a GitLab host.
func gitlabAPI(host string) string {
	return "https://" + host + "/api/v4"
}

// gitlabCredential runs the token command configured for host and returns
// its output, empty if no credential is configured.
func (fc *Client) gitlabCredential(ctx context.Context, host string) (string, error) {
	c := fc.Settings.GitLabFor(host)
	if c == nil {
		return "", nil
	}
	return runTokenCommand(ctx, *c)
}

// runTokenCommand runs the credential's token command and returns its
// output.
func runTokenCommand(ctx context.Context, c config.GitLab) (string, error) {
	if c.TokenCommand == "" {
		return "", fmt.Errorf("gitlab token_command is not set for %s", c.Host)
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", c.TokenCommand)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("gitlab token_command for %s: %w", c.Host, err)
	}
	credential := strings.TrimSpace(string(out))
	if credential == "" {
		return "", fmt.Errorf("gitlab token_command for %s printed nothing", c.Host)
	}
	return credential, nil
}

// CheckGitLab runs the credential's token command and checks that it prints
// a personal access token with the api scope that can read the forge's
// project.
func (fc *Client) CheckGitLab(ctx context.Context, f Forge, c config.GitLab) error {
	credential, err := runTokenCommand(ctx, c)
	if err != nil {
		return err
	}
	auth := map[string]string{"PRIVATE-TOKEN": credential}
	var self struct {
		Scopes []string `json:"scopes"`
	}
	if err := fc.call(ctx, http.MethodGet, gitlabAPI(f.Host)+"/personal_access_tokens/self", auth, nil, &self); err != nil {
		return fmt.Errorf("check the token printed by the gitlab token_command for %s: %w", f.Host, err)
	}
	if !slices.Contains(self.Scopes, "api") {
		return fmt.Errorf("the token printed by the gitlab token_command for %s lacks the api scope, it has %s",
			f.Host, strings.Join(self.Scopes, ", "))
	}
	_, err = fc.gitlabProjectIDs(ctx, f.Host, auth, []string{f.Project})
	return err
}

// gitlabProjectIDs returns the IDs of the projects, whose first is the
// forge's project, and an error for each other project that cannot be looked
// up and is left out. It returns no IDs when the forge's project cannot be
// looked up.
func (fc *Client) gitlabProjectIDs(ctx context.Context, host string, auth map[string]string, projects []string) ([]int, error) {
	var ids []int
	var missing []error
	for i, p := range projects {
		var project struct {
			ID int `json:"id"`
		}
		err := fc.call(ctx, http.MethodGet, gitlabAPI(host)+"/projects/"+url.PathEscape(p), auth, nil, &project)
		if err == nil && project.ID == 0 {
			err = errors.New("GitLab returned no project ID")
		}
		switch {
		case err == nil:
			ids = append(ids, project.ID)
		case i == 0:
			return nil, fmt.Errorf("look up %s on %s: %w", p, host, err)
		default:
			missing = append(missing, fmt.Errorf("%s token does not cover %s: %w", host, p, err))
		}
	}
	return ids, errors.Join(missing...)
}

// gitlabToken creates a fine-grained personal access token of the
// credential's user for the projects, the forge's project first, and checks
// that GitLab granted exactly the requested permissions. It returns nil when
// no credential is configured for the host. The token is returned with an
// error when it leaves out projects that cannot be looked up.
func (fc *Client) gitlabToken(ctx context.Context, f Forge, projects []string) (*Token, error) {
	credential, err := fc.gitlabCredential(ctx, f.Host)
	if err != nil || credential == "" {
		return nil, err
	}
	auth := map[string]string{"PRIVATE-TOKEN": credential}
	ids, missing := fc.gitlabProjectIDs(ctx, f.Host, auth, projects)
	if len(ids) == 0 {
		return nil, missing
	}

	hostname, _ := os.Hostname()
	expiresAt := time.Now().UTC().Add(gitlabLifetime).Format(time.DateOnly)
	scopes := gitlabScopes(ids)
	body := map[string]any{
		"name":            "devc " + hostname,
		"description":     "devc workspace token for " + f.Project,
		"expires_at":      expiresAt,
		"granular_scopes": scopes,
	}
	var created struct {
		ID             int          `json:"id"`
		Token          string       `json:"token"`
		ExpiresAt      string       `json:"expires_at"`
		GranularScopes []scopeGrant `json:"granular_scopes"`
	}
	if err := fc.call(ctx, http.MethodPost, gitlabAPI(f.Host)+"/user/personal_access_tokens", auth, body, &created); err != nil {
		return nil, fmt.Errorf("create %s token for %s: %w", f.Host, f.Project, err)
	}
	if created.Token == "" {
		return nil, errors.New("GitLab returned no token")
	}
	tok := &Token{Kind: GitLab, Host: f.Host, Project: f.Project, Projects: projects, Personal: true, ID: created.ID, Token: created.Token}
	if !grantsRequested(scopes, created.GranularScopes) {
		err := fmt.Errorf("GitLab reported other permissions than requested for %s token %d", f.Host, created.ID)
		if _, revokeErr := fc.revokeGitlabToken(ctx, tok, credential); revokeErr != nil {
			return nil, fmt.Errorf("%w, and revoking it failed: %w", err, revokeErr)
		}
		return nil, fmt.Errorf("%w; revoked it", err)
	}
	expires, err := time.Parse(time.DateOnly, created.ExpiresAt)
	if err != nil {
		expires, _ = time.Parse(time.DateOnly, expiresAt)
	}
	tok.Expires = expires
	return tok, missing
}

// revokeGitlab revokes a GitLab token using the host credential, see
// revokeGitlabToken. Expired personal access tokens are treated as revoked.
func (fc *Client) revokeGitlab(ctx context.Context, tok *Token) (bool, error) {
	if tok.Personal && !time.Now().Before(tok.Expires) {
		return false, nil
	}
	credential, err := fc.gitlabCredential(ctx, tok.Host)
	if err != nil {
		return false, err
	}
	if credential == "" {
		return false, fmt.Errorf("no gitlab credential configured for %s", tok.Host)
	}
	return fc.revokeGitlabToken(ctx, tok, credential)
}

// revokeGitlabToken revokes a personal access token, or a project access
// token cached by an earlier devc version, with credential, and reports
// whether GitLab revoked it. Tokens GitLab no longer has or reports inactive
// are treated as revoked.
func (fc *Client) revokeGitlabToken(ctx context.Context, tok *Token, credential string) (bool, error) {
	auth := map[string]string{"PRIVATE-TOKEN": credential}
	endpoint := fmt.Sprintf("%s/personal_access_tokens/%d", gitlabAPI(tok.Host), tok.ID)
	if !tok.Personal {
		endpoint = fmt.Sprintf("%s/projects/%s/access_tokens/%d", gitlabAPI(tok.Host), url.PathEscape(tok.Project), tok.ID)
	}
	err := fc.call(ctx, http.MethodDelete, endpoint, auth, nil, nil)
	if err == nil {
		return true, nil
	}
	if hasStatus(err, http.StatusNotFound) {
		return false, nil
	}
	var state struct {
		Active bool `json:"active"`
	}
	if fc.call(ctx, http.MethodGet, endpoint, auth, nil, &state) == nil && !state.Active {
		return false, nil
	}
	return false, err
}
