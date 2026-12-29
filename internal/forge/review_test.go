package forge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/antevens/devc/internal/config"
)

// fakeGitHubPulls is a GitHub API with an App installed on owner/repo,
// owned by ownerType, and pulls as the repository's open pull requests.
type fakeGitHubPulls struct {
	mu        sync.Mutex
	ownerType string
	pulls     []map[string]any
	pages     []string
}

func (g *fakeGitHubPulls) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	auth := r.Header.Get("Authorization")
	app := strings.HasPrefix(auth, "Bearer ey")
	installation := auth == "Bearer ghs_x"
	switch path := r.URL.Path; {
	case app && path == "/api/v3/repos/owner/repo/installation":
		json.NewEncoder(w).Encode(map[string]any{"id": 7})
	case app && r.Method == http.MethodPost && path == "/api/v3/app/installations/7/access_tokens":
		json.NewEncoder(w).Encode(map[string]any{"token": "ghs_x", "expires_at": "2099-01-01T00:00:00Z"})
	case app && path == "/api/v3/app":
		json.NewEncoder(w).Encode(map[string]any{"id": 1, "owner": map[string]any{"login": "Me", "type": g.ownerType}})
	case installation && path == "/api/v3/repos/owner/repo/pulls":
		g.pages = append(g.pages, r.URL.Query().Get("page"))
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		size, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		start, end := min((page-1)*size, len(g.pulls)), min(page*size, len(g.pulls))
		json.NewEncoder(w).Encode(g.pulls[start:end])
	case installation && strings.HasPrefix(path, "/api/v3/repos/owner/repo/pulls/"):
		for _, p := range g.pulls {
			if fmt.Sprint(p["number"]) == strings.TrimPrefix(path, "/api/v3/repos/owner/repo/pulls/") {
				json.NewEncoder(w).Encode(p)
				return
			}
		}
		http.NotFound(w, r)
	default:
		http.Error(w, "unexpected "+r.Method+" "+path, http.StatusUnauthorized)
	}
}

// githubPullJSON returns a pull request of the fake GitHub, a draft when
// its number is even.
func githubPullJSON(number int, title string, reviewers ...string) map[string]any {
	var requested []map[string]any
	for _, r := range reviewers {
		requested = append(requested, map[string]any{"login": r})
	}
	return map[string]any{
		"number": number, "title": title, "html_url": fmt.Sprintf("https://gh.example/owner/repo/pull/%d", number),
		"state": "open", "draft": number%2 == 0, "user": map[string]any{"login": "alice"},
		"head": map[string]any{"ref": "feature", "sha": "abc123"}, "base": map[string]any{"ref": "main"},
		"requested_reviewers": requested,
	}
}

// githubReviewClient returns a client of a fake GitHub for owner/repo.
func githubReviewClient(t *testing.T, g *fakeGitHubPulls, user string) (*Client, Forge) {
	t.Helper()
	host, client := fakeForge(t, g.ServeHTTP)
	home := t.TempDir()
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	keyFile := filepath.Join(home, "app.pem")
	writeKey(t, keyFile, false)
	fc := NewClient(config.Settings{GitHub: []config.GitHub{{Host: host, AppID: "1", PrivateKeyFile: keyFile, User: user}}}, home, "/src/repo")
	fc.HTTP = client
	return fc, Forge{Kind: GitHub, Host: host, Project: "owner/repo"}
}

func TestGitHubChanges(t *testing.T) {
	g := &fakeGitHubPulls{ownerType: "User"}
	for n := 1; n <= 150; n++ {
		switch n {
		case 7:
			g.pulls = append(g.pulls, githubPullJSON(n, "requested", "bob", "me"))
		case 30:
			g.pulls = append(g.pulls, githubPullJSON(n, "mine", "bob"))
			g.pulls[len(g.pulls)-1]["user"] = map[string]any{"login": "ME"}
		case 120:
			g.pulls = append(g.pulls, githubPullJSON(n, "requested later"))
			g.pulls[len(g.pulls)-1]["requested_reviewers"] = []map[string]any{{"login": "ME"}}
		default:
			g.pulls = append(g.pulls, githubPullJSON(n, "other", "bob"))
		}
	}
	fc, f := githubReviewClient(t, g, "")

	changes, err := fc.Changes(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range changes {
		got = append(got, fmt.Sprintf("%s %s", c.Ref(), c.Role))
	}
	if want := []string{"#120 reviewer", "#30 author", "#7 reviewer"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("changes = %v, want %v", got, want)
	}
	want := Change{Forge: f, Role: Reviewer, Number: 7, Title: "requested", Author: "alice", Source: "feature", Target: "main", SHA: "abc123",
		URL: "https://gh.example/owner/repo/pull/7", State: "open"}
	if !reflect.DeepEqual(changes[2], want) {
		t.Errorf("change = %+v, want %+v", changes[2], want)
	}
	if !reflect.DeepEqual(g.pages, []string{"1", "2"}) {
		t.Errorf("pages = %v", g.pages)
	}

	change, err := fc.Change(context.Background(), f, 120)
	if err != nil || change.Title != "requested later" || !change.Draft || change.Role != Reviewer {
		t.Errorf("Change(120) = %+v, %v", change, err)
	}
	if change, err := fc.Change(context.Background(), f, 30); err != nil || change.Role != Author {
		t.Errorf("Change(30) = %+v, %v", change, err)
	}
	if change, err := fc.Change(context.Background(), f, 1); err != nil || change.Role != Reviewer {
		t.Errorf("Change(1) = %+v, %v", change, err)
	}
	if _, err := fc.Change(context.Background(), f, 999); err == nil || err.Error() != "owner/repo has no #999" {
		t.Errorf("Change(999): %v", err)
	}
}

func TestGitHubReviewUser(t *testing.T) {
	g := &fakeGitHubPulls{ownerType: "Organization", pulls: []map[string]any{githubPullJSON(3, "for carol", "carol")}}
	fc, f := githubReviewClient(t, g, "")
	if _, err := fc.Changes(context.Background(), f); err == nil || !strings.Contains(err.Error(), "set user in the github entry") {
		t.Errorf("App of an organization without user: %v", err)
	}
	if _, err := fc.Change(context.Background(), f, 3); err == nil || !strings.Contains(err.Error(), "set user in the github entry") {
		t.Errorf("Change of an App of an organization without user: %v", err)
	}
	fc, f = githubReviewClient(t, g, "carol")
	if changes, err := fc.Changes(context.Background(), f); err != nil || len(changes) != 1 || changes[0].Number != 3 {
		t.Errorf("configured user: %+v, %v", changes, err)
	}
}

// gitlabMRJSON returns a merge request of the fake GitLab by author, with
// the reviewers.
func gitlabMRJSON(iid int, author string, reviewers ...string) map[string]any {
	requested := []map[string]any{}
	for _, r := range reviewers {
		requested = append(requested, map[string]any{"username": r})
	}
	return map[string]any{
		"iid": iid, "title": fmt.Sprintf("Fix %d", iid), "web_url": fmt.Sprintf("https://gl.example/group/repo/-/merge_requests/%d", iid),
		"state": "opened", "draft": false, "sha": "def456", "source_branch": "fix", "target_branch": "main",
		"author": map[string]any{"username": author}, "reviewers": requested,
	}
}

func TestGitLabChanges(t *testing.T) {
	fc, f, g := gitlabClient(t)
	g.set(func() {
		g.mergeRequests = []map[string]any{
			gitlabMRJSON(20, "me"), gitlabMRJSON(15, "me", "me"), gitlabMRJSON(12, "dave", "me"), gitlabMRJSON(9, "dave", "erin"),
		}
	})

	changes, err := fc.Changes(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range changes {
		got = append(got, fmt.Sprintf("%s %s", c.Ref(), c.Role))
	}
	if want := []string{"!20 author", "!15 author", "!12 reviewer"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("changes = %v, want %v", got, want)
	}
	want := Change{Forge: f, Role: Reviewer, Number: 12, Title: "Fix 12", Author: "dave", Source: "fix", Target: "main", SHA: "def456",
		URL: "https://gl.example/group/repo/-/merge_requests/12", State: "opened"}
	if !reflect.DeepEqual(changes[2], want) {
		t.Errorf("change = %+v, want %+v", changes[2], want)
	}
	g.set(func() {
		var filters []string
		for _, q := range g.mrQueries {
			filters = append(filters, fmt.Sprintf("%s author=%s reviewer=%s", q.Get("state"), q.Get("author_username"), q.Get("reviewer_username")))
		}
		if want := []string{"opened author=me reviewer=", "opened author= reviewer=me"}; !reflect.DeepEqual(filters, want) {
			t.Errorf("queries = %v, want %v", filters, want)
		}
	})

	if change, err := fc.Change(context.Background(), f, 12); err != nil || change.Source != "fix" || change.Role != Reviewer {
		t.Errorf("Change(12) = %+v, %v", change, err)
	}
	if change, err := fc.Change(context.Background(), f, 20); err != nil || change.Role != Author {
		t.Errorf("Change(20) = %+v, %v", change, err)
	}
	if _, err := fc.Change(context.Background(), f, 13); err == nil || err.Error() != "group/repo has no !13" {
		t.Errorf("Change(13): %v", err)
	}
}

func TestReviewWithoutCredential(t *testing.T) {
	fc := NewClient(config.Settings{}, t.TempDir(), "/src/repo")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	for _, f := range []Forge{{Kind: GitHub, Host: "github.com", Project: "o/r"}, {Kind: GitLab, Host: "gitlab.com", Project: "g/r"}} {
		if _, err := fc.Changes(context.Background(), f); err == nil || !strings.Contains(err.Error(), "no credential for") {
			t.Errorf("%s: %v", f.Host, err)
		}
	}
}

func TestRepoPath(t *testing.T) {
	if got := repoPath("group/sub group/re?po"); got != "group/sub%20group/re%3Fpo" {
		t.Errorf("repoPath = %s", got)
	}
}
