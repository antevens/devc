// Package forge detects the GitHub and GitLab repositories of a workspace,
// installs their command line tools in a container and gives the container
// tokens limited to those repositories.
package forge

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/antevens/devc/internal/config"
)

// Kind is the type of a forge.
type Kind string

// Forge kinds.
const (
	GitHub Kind = "github"
	GitLab Kind = "gitlab"
)

// Forge is a GitHub or GitLab host the workspace uses.
type Forge struct {
	Kind Kind
	Host string
	// Project is the repository path, empty when the forge was detected from
	// files in the workspace only.
	Project string
	// Submodules are the sorted repository paths on Host of the workspace's
	// submodules, other than Project, and of the submodules of checked out
	// submodules.
	Submodules []string
	// SSHURLs are the SSH URL prefixes of the host.
	SSHURLs []string
}

// Detect returns the forges of the workspace's git remotes, origin first,
// then of .github, .gitlab-ci.yml or .gitlab in the workspace. Only the first
// repository on each host is returned, with the workspace's submodules on
// the host.
func Detect(workspace string, s config.Settings) []Forge {
	var forges []Forge
	seen := map[string]bool{}
	remotes := gitRemotes(workspace)
	var subs []remote
	if len(remotes) > 0 {
		subs = submodules(workspace, remotes[0], map[string]bool{})
	}
	for _, raw := range remotes {
		r, ok := parseRemote(raw)
		if !ok || seen[r.host] {
			continue
		}
		kind := kindOf(r.host, s)
		if kind == "" {
			continue
		}
		seen[r.host] = true
		forges = append(forges, Forge{Kind: kind, Host: r.host, Project: r.path, Submodules: projectsOn(r.host, r.path, subs), SSHURLs: r.sshURLs()})
	}

	has := func(kind Kind) bool {
		for _, f := range forges {
			if f.Kind == kind {
				return true
			}
		}
		return false
	}
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(workspace, name))
		return err == nil
	}
	if !has(GitHub) && exists(".github") {
		forges = append(forges, Forge{Kind: GitHub, Host: "github.com"})
	}
	if !has(GitLab) && (exists(".gitlab-ci.yml") || exists(".gitlab")) {
		forges = append(forges, Forge{Kind: GitLab, Host: "gitlab.com"})
	}
	return forges
}

// HasCredential reports whether the settings have a credential for the
// forge's host.
func (f Forge) HasCredential(s config.Settings) bool {
	switch f.Kind {
	case GitHub:
		return s.GitHubFor(f.Host) != nil
	case GitLab:
		return s.GitLabFor(f.Host) != nil
	}
	return false
}

// ExcludedSubmodules returns the submodule projects that a GitLab token for
// the forge leaves out because they match none of the projects configured
// for its host. It returns nil when the forge is not on GitLab, has no
// project or credential, or its project matches none of the projects.
func (f Forge) ExcludedSubmodules(s config.Settings) []string {
	c := s.GitLabFor(f.Host)
	if f.Kind != GitLab || f.Project == "" || c == nil || !c.Allows(f.Project) {
		return nil
	}
	var excluded []string
	for _, p := range f.Submodules {
		if !c.Allows(p) {
			excluded = append(excluded, p)
		}
	}
	return excluded
}

// Remote returns a forge of the kind for one of the workspace's git
// remotes, origin first, on host or, when host is empty, on any host: the
// first remote on a host of the kind, else the first on a host of no known
// kind. It reports false when there is none.
func Remote(workspace string, kind Kind, host string, s config.Settings) (Forge, bool) {
	var unknown []remote
	for _, raw := range gitRemotes(workspace) {
		r, ok := parseRemote(raw)
		if !ok || (host != "" && r.host != host) {
			continue
		}
		switch kindOf(r.host, s) {
		case kind:
			return Forge{Kind: kind, Host: r.host, Project: r.path, SSHURLs: r.sshURLs()}, true
		case "":
			unknown = append(unknown, r)
		}
	}
	if len(unknown) == 0 {
		return Forge{}, false
	}
	r := unknown[0]
	return Forge{Kind: kind, Host: r.host, Project: r.path, SSHURLs: r.sshURLs()}, true
}

// kindOf returns the forge kind of host, empty if it is not a known forge.
func kindOf(host string, s config.Settings) Kind {
	switch {
	case s.GitHubFor(host) != nil, host == "github.com":
		return GitHub
	case s.GitLabFor(host) != nil, strings.Contains(host, "gitlab"):
		return GitLab
	}
	return ""
}

// gitRemotes returns the URLs of the workspace's git remotes, origin first.
func gitRemotes(workspace string) []string {
	out, err := exec.Command("git", "-C", workspace, "remote").Output()
	if err != nil {
		return nil
	}
	names := strings.Fields(string(out))
	for i, name := range names {
		if name == "origin" {
			names[0], names[i] = names[i], names[0]
		}
	}
	var urls []string
	for _, name := range names {
		out, err := exec.Command("git", "-C", workspace, "remote", "get-url", name).Output()
		if err == nil {
			urls = append(urls, strings.TrimSpace(string(out)))
		}
	}
	return urls
}

// submodules returns the remotes of the submodules listed in the .gitmodules
// of the repository in dir and, recursively, of the submodules checked out in
// it. Relative submodule URLs are resolved against base, the URL of the
// repository's remote. seen holds the directories already read.
func submodules(dir, base string, seen map[string]bool) []remote {
	if seen[dir] {
		return nil
	}
	seen[dir] = true
	out, err := exec.Command("git", "config", "--file", filepath.Join(dir, ".gitmodules"),
		"--null", "--get-regexp", `^submodule\..*\.(url|path)$`).Output()
	if err != nil {
		return nil
	}
	urls, paths := map[string]string{}, map[string]string{}
	var names []string
	for entry := range strings.SplitSeq(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		key, value, _ := strings.Cut(entry, "\n")
		key = strings.TrimPrefix(key, "submodule.")
		if name, ok := strings.CutSuffix(key, ".url"); ok {
			if _, listed := urls[name]; !listed {
				names = append(names, name)
			}
			urls[name] = value
		} else if name, ok := strings.CutSuffix(key, ".path"); ok {
			paths[name] = value
		}
	}

	var subs []remote
	for _, name := range names {
		raw := urls[name]
		if strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, "../") {
			resolved, ok := resolveURL(base, raw)
			if !ok {
				continue
			}
			raw = resolved
		}
		r, ok := parseRemote(raw)
		if !ok {
			continue
		}
		subs = append(subs, r)
		if p := paths[name]; p != "" && filepath.IsLocal(p) {
			subs = append(subs, submodules(filepath.Join(dir, p), raw, seen)...)
		}
	}
	return subs
}

// resolveURL resolves a submodule URL starting with ./ or ../ against base as
// git does: base is taken as a directory, and each ../ removes one of its
// path components. It reports false when rel climbs above base's host.
func resolveURL(base, rel string) (string, bool) {
	var prefix, sep, rest string
	if i := strings.Index(base, "://"); i >= 0 {
		j := strings.Index(base[i+3:], "/")
		if j < 0 {
			return "", false
		}
		prefix, sep, rest = base[:i+3+j], "/", base[i+3+j+1:]
	} else {
		host, p, ok := strings.Cut(base, ":")
		if !ok {
			return "", false
		}
		prefix, sep, rest = host+":", "", p
	}
	var parts []string
	if rest = strings.Trim(rest, "/"); rest != "" {
		parts = strings.Split(rest, "/")
	}
	for {
		if after, ok := strings.CutPrefix(rel, "./"); ok {
			rel = after
			continue
		}
		after, ok := strings.CutPrefix(rel, "../")
		if !ok {
			break
		}
		if len(parts) == 0 {
			return "", false
		}
		parts, rel = parts[:len(parts)-1], after
	}
	return prefix + sep + strings.Join(append(parts, rel), "/"), true
}

// projectsOn returns the sorted, distinct paths of the remotes on host other
// than project, nil if there are none.
func projectsOn(host, project string, remotes []remote) []string {
	var paths []string
	for _, r := range remotes {
		if r.host == host && r.path != project && !slices.Contains(paths, r.path) {
			paths = append(paths, r.path)
		}
	}
	slices.Sort(paths)
	return paths
}

// remote is a parsed git remote URL.
type remote struct {
	host, path string
	// sshPort is the port of an ssh:// URL, empty if none is given.
	sshPort string
}

// parseRemote parses HTTPS, ssh:// and scp-like [user@]host:path remote
// URLs. It rejects hosts validHost and paths validPath rejects.
func parseRemote(raw string) (remote, bool) {
	var r remote
	if !strings.Contains(raw, "://") {
		hostPath := raw[strings.LastIndex(raw, "@")+1:]
		host, path, ok := strings.Cut(hostPath, ":")
		if !ok || strings.Contains(host, "/") {
			return r, false
		}
		r.host, r.path = host, path
	} else {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return r, false
		}
		switch u.Scheme {
		case "https", "http":
		case "ssh", "git+ssh":
			r.sshPort = u.Port()
		default:
			return r, false
		}
		r.host, r.path = u.Hostname(), u.Path
	}
	r.path = strings.TrimSuffix(strings.Trim(r.path, "/"), ".git")
	if !validHost(r.host) || !validPath(r.path) {
		return r, false
	}
	return r, true
}

// validPath reports whether path is a GitHub or GitLab repository path:
// slash separated names of letters, digits, dots, hyphens and underscores,
// other than . and .., so that it can be printed and quoted as is.
func validPath(path string) bool {
	for name := range strings.SplitSeq(path, "/") {
		if name == "" || name == "." || name == ".." {
			return false
		}
		for i := range len(name) {
			if c := name[i]; !isAlphanumeric(c) && c != '.' && c != '-' && c != '_' {
				return false
			}
		}
	}
	return true
}

// validHost reports whether host starts with a letter or digit and has only
// letters, digits, dots, hyphens and underscores, so that it can be used in
// URLs and command lines as is.
func validHost(host string) bool {
	if host == "" || !isAlphanumeric(host[0]) {
		return false
	}
	for i := range len(host) {
		if c := host[i]; !isAlphanumeric(c) && c != '.' && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func isAlphanumeric(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

// sshURLs returns the SSH URL prefixes of the remote's host.
func (r remote) sshURLs() []string {
	urls := []string{"git@" + r.host + ":", "ssh://git@" + r.host + "/"}
	if r.sshPort != "" {
		urls = append(urls, "ssh://git@"+r.host+":"+r.sshPort+"/")
	}
	return urls
}
