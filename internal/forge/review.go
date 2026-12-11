package forge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/antevens/devc/internal/config"
)

// Change is a GitHub pull request or a GitLab merge request.
type Change struct {
	Forge Forge
	// Number is the pull request's number or the merge request's IID.
	Number int
	Title  string
	Author string
	// Source and Target are the branches the change merges from and into.
	Source, Target string
	// SHA is the source's head commit.
	SHA   string
	URL   string
	State string
	Draft bool
}

// Ref returns the change's reference: #number on GitHub, !number on GitLab.
func (c *Change) Ref() string {
	if c.Forge.Kind == GitLab {
		return "!" + strconv.Itoa(c.Number)
	}
	return "#" + strconv.Itoa(c.Number)
}

// pageSize is the number of changes requested per page.
const pageSize = 100

// Token returns a token for the forge's repositories, the cached one while
// it is valid, describing a new one to notify. A token that leaves out
// submodule projects GitLab could not find is returned without error;
// installing it in a container reports them.
func (fc *Client) Token(ctx context.Context, f Forge, notify func(string)) (*Token, error) {
	unlock, err := fc.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	tokens, err := fc.tokens(ctx, []Forge{f}, notify)
	if len(tokens) == 0 {
		if err == nil {
			err = fmt.Errorf("no credential for %s, see devc help credential", f.Host)
		}
		return nil, err
	}
	return tokens[0], nil
}

// ReviewRequests returns the open changes of the forge's repository that
// request the review of its user: on GitHub the user configured for the
// App, else the App's owner when it is a user, and on GitLab the
// credential's user. A token created for the requests is described to
// notify.
func (fc *Client) ReviewRequests(ctx context.Context, f Forge, notify func(string)) ([]Change, error) {
	tok, err := fc.Token(ctx, f, notify)
	if err != nil {
		return nil, err
	}
	switch f.Kind {
	case GitHub:
		user, err := fc.githubUser(ctx, f)
		if err != nil {
			return nil, err
		}
		return fc.githubReviewRequests(ctx, f, tok, user)
	case GitLab:
		return fc.gitlabReviewRequests(ctx, f, tok)
	}
	return nil, fmt.Errorf("unknown forge %s", f.Kind)
}

// Change returns the change of the forge's repository with the number. A
// token created for the request is described to notify.
func (fc *Client) Change(ctx context.Context, f Forge, number int, notify func(string)) (*Change, error) {
	tok, err := fc.Token(ctx, f, notify)
	if err != nil {
		return nil, err
	}
	switch f.Kind {
	case GitHub:
		var pull githubPull
		err = fc.call(ctx, http.MethodGet, fmt.Sprintf("%s/repos/%s/pulls/%d", githubAPI(f.Host), repoPath(f.Project), number), githubAuth(tok), nil, &pull)
		if err == nil {
			return pull.change(f), nil
		}
	case GitLab:
		var mr gitlabMergeRequest
		err = fc.call(ctx, http.MethodGet, fmt.Sprintf("%s/projects/%s/merge_requests/%d", gitlabAPI(f.Host), url.PathEscape(f.Project), number), gitlabAuth(tok), nil, &mr)
		if err == nil {
			return mr.change(f), nil
		}
	default:
		return nil, fmt.Errorf("unknown forge %s", f.Kind)
	}
	ref := (&Change{Forge: f, Number: number}).Ref()
	if hasStatus(err, http.StatusNotFound) {
		return nil, fmt.Errorf("%s has no %s", f.Project, ref)
	}
	return nil, fmt.Errorf("get %s of %s: %w", ref, f.Project, err)
}

// repoPath returns a repository path with each component escaped.
func repoPath(project string) string {
	parts := strings.Split(project, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func githubAuth(tok *Token) map[string]string {
	return map[string]string{"Authorization": "Bearer " + tok.Token, "X-GitHub-Api-Version": "2022-11-28"}
}

func gitlabAuth(tok *Token) map[string]string {
	return map[string]string{"PRIVATE-TOKEN": tok.Token}
}

// githubPull is a GitHub pull request.
type githubPull struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	HTMLURL string `json:"html_url"`
	State   string `json:"state"`
	Draft   bool   `json:"draft"`
	User    struct {
		Login string `json:"login"`
	} `json:"user"`
	Head struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
	RequestedReviewers []struct {
		Login string `json:"login"`
	} `json:"requested_reviewers"`
}

func (p *githubPull) change(f Forge) *Change {
	return &Change{Forge: f, Number: p.Number, Title: p.Title, Author: p.User.Login, Source: p.Head.Ref, Target: p.Base.Ref,
		SHA: p.Head.SHA, URL: p.HTMLURL, State: p.State, Draft: p.Draft}
}

// requests reports whether the pull request requests the review of user.
func (p *githubPull) requests(user string) bool {
	for _, r := range p.RequestedReviewers {
		if strings.EqualFold(r.Login, user) {
			return true
		}
	}
	return false
}

// githubUser returns the GitHub login whose review requests are listed on
// the forge's host: the user configured for the App, else the App's owner
// when it is a user.
func (fc *Client) githubUser(ctx context.Context, f Forge) (string, error) {
	app := fc.Settings.GitHubFor(f.Host)
	if app == nil {
		return "", fmt.Errorf("no credential for %s, see devc help credential", f.Host)
	}
	if app.User != "" {
		return app.User, nil
	}
	auth, err := fc.appAuth(f, *app)
	if err != nil {
		return "", err
	}
	var registered struct {
		Owner struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"owner"`
	}
	if err := fc.call(ctx, http.MethodGet, githubAPI(f.Host)+"/app", auth, nil, &registered); err != nil {
		return "", fmt.Errorf("get GitHub App %s: %w", app.AppID, err)
	}
	if registered.Owner.Type != "User" || registered.Owner.Login == "" {
		return "", fmt.Errorf("GitHub App %s is not owned by a user; set user in the github entry for %s in %s to your GitHub login",
			app.AppID, f.Host, config.Path(fc.Home))
	}
	return registered.Owner.Login, nil
}

// githubReviewRequests returns the open pull requests of the forge's
// repository that request the review of user.
func (fc *Client) githubReviewRequests(ctx context.Context, f Forge, tok *Token, user string) ([]Change, error) {
	var changes []Change
	for page := 1; ; page++ {
		var pulls []githubPull
		endpoint := fmt.Sprintf("%s/repos/%s/pulls?state=open&per_page=%d&page=%d", githubAPI(f.Host), repoPath(f.Project), pageSize, page)
		if err := fc.call(ctx, http.MethodGet, endpoint, githubAuth(tok), nil, &pulls); err != nil {
			return nil, fmt.Errorf("list the pull requests of %s: %w", f.Project, err)
		}
		for _, p := range pulls {
			if p.requests(user) {
				changes = append(changes, *p.change(f))
			}
		}
		if len(pulls) < pageSize {
			return changes, nil
		}
	}
}

// gitlabMergeRequest is a GitLab merge request.
type gitlabMergeRequest struct {
	IID          int    `json:"iid"`
	Title        string `json:"title"`
	WebURL       string `json:"web_url"`
	State        string `json:"state"`
	Draft        bool   `json:"draft"`
	SHA          string `json:"sha"`
	SourceBranch string `json:"source_branch"`
	TargetBranch string `json:"target_branch"`
	Author       struct {
		Username string `json:"username"`
	} `json:"author"`
}

func (mr *gitlabMergeRequest) change(f Forge) *Change {
	return &Change{Forge: f, Number: mr.IID, Title: mr.Title, Author: mr.Author.Username, Source: mr.SourceBranch,
		Target: mr.TargetBranch, SHA: mr.SHA, URL: mr.WebURL, State: mr.State, Draft: mr.Draft}
}

// gitlabReviewRequests returns the open merge requests of the forge's
// project that have the token's user as reviewer.
func (fc *Client) gitlabReviewRequests(ctx context.Context, f Forge, tok *Token) ([]Change, error) {
	var user struct {
		Username string `json:"username"`
	}
	if err := fc.call(ctx, http.MethodGet, gitlabAPI(f.Host)+"/user", gitlabAuth(tok), nil, &user); err != nil {
		return nil, fmt.Errorf("get the user of the %s token: %w", f.Host, err)
	}
	if user.Username == "" {
		return nil, errors.New("GitLab returned no username for the token")
	}
	var changes []Change
	for page := 1; ; page++ {
		var mrs []gitlabMergeRequest
		endpoint := fmt.Sprintf("%s/projects/%s/merge_requests?state=opened&reviewer_username=%s&per_page=%d&page=%d",
			gitlabAPI(f.Host), url.PathEscape(f.Project), url.QueryEscape(user.Username), pageSize, page)
		if err := fc.call(ctx, http.MethodGet, endpoint, gitlabAuth(tok), nil, &mrs); err != nil {
			return nil, fmt.Errorf("list the merge requests of %s: %w", f.Project, err)
		}
		for _, mr := range mrs {
			changes = append(changes, *mr.change(f))
		}
		if len(mrs) < pageSize {
			return changes, nil
		}
	}
}
