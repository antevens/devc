package forge

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/antevens/devc/internal/config"
)

// Role is the user's part in a change.
type Role string

const (
	// Reviewer is the role of a change the user did not author.
	Reviewer Role = "reviewer"
	// Author is the role of a change the user authored.
	Author Role = "author"
)

// Change is a GitHub pull request or a GitLab merge request.
type Change struct {
	Forge Forge
	Role  Role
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
// it is valid. A token that leaves out submodule projects GitLab could not
// find is returned without error; installing it in a container reports
// them.
func (fc *Client) Token(ctx context.Context, f Forge) (*Token, error) {
	unlock, err := fc.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	tokens, err := fc.tokens(ctx, []Forge{f})
	if len(tokens) == 0 {
		if err == nil {
			err = fmt.Errorf("no credential for %s, see devc help credential", f.Host)
		}
		return nil, err
	}
	return tokens[0], nil
}

// Changes returns the open changes of the forge's repository that request
// the review of its user or that its user authored, newest first: on GitHub
// the user is the one configured for the App, else the App's owner when it
// is a user, and on GitLab the credential's user.
func (fc *Client) Changes(ctx context.Context, f Forge) ([]Change, error) {
	tok, err := fc.Token(ctx, f)
	if err != nil {
		return nil, err
	}
	user, err := fc.user(ctx, f, tok)
	if err != nil {
		return nil, err
	}
	var changes []Change
	switch f.Kind {
	case GitHub:
		changes, err = fc.githubChanges(ctx, f, tok, user)
	case GitLab:
		changes, err = fc.gitlabChanges(ctx, f, tok, user)
	default:
		return nil, fmt.Errorf("unknown forge %s", f.Kind)
	}
	if err != nil {
		return nil, err
	}
	slices.SortFunc(changes, func(a, b Change) int { return cmp.Compare(b.Number, a.Number) })
	return changes, nil
}

// Change returns the change of the forge's repository with the number, with
// the Author role when the forge's user authored it and Reviewer otherwise.
func (fc *Client) Change(ctx context.Context, f Forge, number int) (*Change, error) {
	tok, err := fc.Token(ctx, f)
	if err != nil {
		return nil, err
	}
	change, err := fc.change(ctx, f, tok, number)
	if err != nil {
		return nil, err
	}
	user, err := fc.user(ctx, f, tok)
	if err != nil {
		return nil, err
	}
	change.Role = Reviewer
	if strings.EqualFold(change.Author, user) {
		change.Role = Author
	}
	return change, nil
}

// change returns the change of the forge's repository with the number,
// without its role.
func (fc *Client) change(ctx context.Context, f Forge, tok *Token, number int) (*Change, error) {
	var err error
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

// user returns the forge's user, whose changes and review requests are
// listed: on GitHub the user configured for the App, else the App's owner
// when it is a user, and on GitLab the user of tok.
func (fc *Client) user(ctx context.Context, f Forge, tok *Token) (string, error) {
	switch f.Kind {
	case GitHub:
		return fc.githubUser(ctx, f)
	case GitLab:
		return fc.gitlabUser(ctx, f, tok)
	}
	return "", fmt.Errorf("unknown forge %s", f.Kind)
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

// githubUser returns the GitHub login whose changes and review requests
// are listed on the forge's host: the user configured for the App, else the
// App's owner when it is a user.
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

// githubChanges returns the open pull requests of the forge's repository
// that user authored or that request the review of user.
func (fc *Client) githubChanges(ctx context.Context, f Forge, tok *Token, user string) ([]Change, error) {
	var changes []Change
	for page := 1; ; page++ {
		var pulls []githubPull
		endpoint := fmt.Sprintf("%s/repos/%s/pulls?state=open&per_page=%d&page=%d", githubAPI(f.Host), repoPath(f.Project), pageSize, page)
		if err := fc.call(ctx, http.MethodGet, endpoint, githubAuth(tok), nil, &pulls); err != nil {
			return nil, fmt.Errorf("list the pull requests of %s: %w", f.Project, err)
		}
		for _, p := range pulls {
			change := p.change(f)
			switch {
			case strings.EqualFold(p.User.Login, user):
				change.Role = Author
			case p.requests(user):
				change.Role = Reviewer
			default:
				continue
			}
			changes = append(changes, *change)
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

// gitlabUser returns the username of the user of tok.
func (fc *Client) gitlabUser(ctx context.Context, f Forge, tok *Token) (string, error) {
	var user struct {
		Username string `json:"username"`
	}
	if err := fc.call(ctx, http.MethodGet, gitlabAPI(f.Host)+"/user", gitlabAuth(tok), nil, &user); err != nil {
		return "", fmt.Errorf("get the user of the %s token: %w", f.Host, err)
	}
	if user.Username == "" {
		return "", errors.New("GitLab returned no username for the token")
	}
	return user.Username, nil
}

// gitlabChanges returns the open merge requests of the forge's project
// that user authored or that have user as reviewer.
func (fc *Client) gitlabChanges(ctx context.Context, f Forge, tok *Token, user string) ([]Change, error) {
	authored, err := fc.gitlabMergeRequests(ctx, f, tok, "author_username", user)
	if err != nil {
		return nil, err
	}
	reviewing, err := fc.gitlabMergeRequests(ctx, f, tok, "reviewer_username", user)
	if err != nil {
		return nil, err
	}
	var changes []Change
	seen := make(map[int]bool)
	for _, c := range authored {
		c.Role = Author
		changes = append(changes, c)
		seen[c.Number] = true
	}
	for _, c := range reviewing {
		if !seen[c.Number] {
			c.Role = Reviewer
			changes = append(changes, c)
		}
	}
	return changes, nil
}

// gitlabMergeRequests returns the open merge requests of the forge's
// project whose filter, a parameter of the GitLab merge requests API such
// as author_username, has the value.
func (fc *Client) gitlabMergeRequests(ctx context.Context, f Forge, tok *Token, filter, value string) ([]Change, error) {
	var changes []Change
	for page := 1; ; page++ {
		var mrs []gitlabMergeRequest
		endpoint := fmt.Sprintf("%s/projects/%s/merge_requests?state=opened&%s=%s&per_page=%d&page=%d",
			gitlabAPI(f.Host), url.PathEscape(f.Project), filter, url.QueryEscape(value), pageSize, page)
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
