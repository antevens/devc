package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/antevens/devc/internal/config"
	"github.com/antevens/devc/internal/forge"
)

const credentialUsage = `Usage: devc credential gitlab [--host HOST] [--token-command CMD]
                              [--project PATTERN]...
       devc credential github [--host HOST] --create
       devc credential github [--host HOST] --app-id ID --key FILE

Add the credential devc creates repository tokens with to
~/.config/devc/config.json, for the host of one of the workspace's git
remotes. Without --host it is the first remote, origin first, on a known
host of the forge, else the first on a host of no known forge. The
credential is checked against the remote's repository before it is added.
The directory is created with mode 700 and the file written with mode 600;
other settings in it are kept, its formatting is not.

When the file has a credential for the host, devc credential keeps it and
checks it against the remote's repository instead: it reports that the
credential covers the repository, or what to change, such as the page
adding the repository to a GitHub App's installation. The --project
patterns a GitLab credential lacks are added to it when it passes the check
with them.

The credential stays on the host. Containers of workspaces with a remote on
the host get tokens created with it, limited to their repositories.

GitLab, 19.6 or later:
  --host HOST          Host of the remote
  --token-command CMD  Command printing a personal access token with the api
                       scope, run on the host whenever devc creates or
                       revokes a token. Default:
                       glab config get token --host HOST
  --project PATTERN    path.Match pattern of the project paths tokens may
                       cover, such as group/*, repeated for more patterns.
                       The workspace's project must match one, and the
                       projects of its submodules that match are covered
                       too. Without patterns, tokens cover the workspace's
                       project and all its submodule projects on the host.
                       The container can change the workspace's git remotes
                       and .gitmodules, so the patterns are what limits the
                       projects its tokens can cover.

GitHub:
  --host HOST          Host of the remote
  --create             Register a GitHub App for the credential, see below
  --app-id ID          ID of a registered GitHub App
  --key FILE           The App's private key file

  GitHub has no API to create a narrower token from the one gh is logged in
  with, so devc creates tokens with a GitHub App, registered once on the
  account or organization owning the repositories.

  With --create, devc registers the App on the owner of the workspace's
  repository. It prints a local address to open in a browser on the same
  host, logged in to GitHub, which sends GitHub the App's settings: no
  webhook, only installable on the owner, and the Contents and Pull requests
  repository permissions set to read and write. Once the App is created on
  GitHub, devc saves its private key in ~/.config/devc with mode 600, adds
  the App to the settings, and sends the browser on to the App's install
  page with the repository selected, where Install completes the setup.
  devc finds the repository without logging in when it is public, else with
  gh when gh is logged in to the host; otherwise select the repository on
  the install page. On GitHub Enterprise Server the browser goes to the
  App's page instead. devc waits until the App is installed on the
  repository.

  To register the App by hand instead:

  1. Open this link, which turns the webhook off and sets the Contents and
     Pull requests repository permissions to read and write:
     https://github.com/settings/apps/new?public=false&webhook_active=false&contents=write&pull_requests=write
     For an organization, replace settings/ with organizations/ORG/settings/.
     On GitHub Enterprise Server, replace github.com with its host.
  2. Enter a name, unique on the host, and a homepage URL, keep "Only on this
     account" and create the App. It can then only be installed on the
     account that registered it.
  3. Note the App ID shown on the App's page, generate a private key, and
     save the downloaded file with mode 600, such as
     ~/.config/devc/github-app.pem.
  4. Click Install App and install it on the account, on all repositories or
     only selected ones. Each token covers the workspace's repository only,
     either way. Repositories are added to an installation on its settings
     page; devc names the page when a repository is missing.

The settings written by hand:

  {
    "gitlab": [
      {"host": "gitlab.com",
       "token_command": "glab config get token --host gitlab.com",
       "projects": ["group/*"]}
    ],
    "github": [
      {"host": "github.com", "app_id": "123456",
       "private_key_file": "~/.config/devc/github-app.pem",
       "user": "octocat"}
    ]
  }

The optional user of a github entry is the GitHub login devc review lists
review requests for; without it, the App's owner when that is a user.

GitLab hosts without gitlab in their name are only recognised with an entry.
When a session starts, and on devc up, devc names each repository of the
workspace's git remotes that gets no token for lack of a credential, and
each submodule project a GitLab token leaves out because it matches none of
the credential's projects patterns, with the devc credential command adding
patterns for their groups.

devc describes each token it creates or revokes on stderr: its host, ID,
projects and expiry, and why it replaces the previous token. Tokens renewed
while a session runs are described in ~/.local/state/devc/devc.log instead.
`

// stringList is a flag collecting each value it is given.
type stringList []string

func (l *stringList) String() string {
	return strings.Join(*l, ",")
}

func (l *stringList) Set(value string) error {
	*l = append(*l, value)
	return nil
}

// credentialOptions are the options of devc credential.
type credentialOptions struct {
	tokenCommand string
	projects     []string
	create       bool
	appID        string
	keyFile      string
}

// credential adds the GitLab or GitHub credential for the host of one of
// the workspace's git remotes to the devc settings, after checking it. When
// the settings have a credential for the host, it checks that one instead.
func credential(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("credential: missing gitlab or github, see devc help credential")
	}
	if args[0] == "-h" || args[0] == "--help" {
		_, err := fmt.Fprint(out, credentialUsage)
		return err
	}

	kind := forge.Kind(args[0])
	flags := flag.NewFlagSet("credential", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	host := flags.String("host", "", "")
	var opts credentialOptions
	var projects stringList
	switch kind {
	case forge.GitLab:
		flags.StringVar(&opts.tokenCommand, "token-command", "", "")
		flags.Var(&projects, "project", "")
	case forge.GitHub:
		flags.BoolVar(&opts.create, "create", false, "")
		flags.StringVar(&opts.appID, "app-id", "", "")
		flags.StringVar(&opts.keyFile, "key", "", "")
	default:
		return fmt.Errorf("credential: unknown forge %s, want gitlab or github", args[0])
	}
	err := flags.Parse(args[1:])
	if errors.Is(err, flag.ErrHelp) {
		_, err := fmt.Fprint(out, credentialUsage)
		return err
	}
	if err != nil {
		return fmt.Errorf("credential: %w", err)
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("credential: unexpected argument %s", flags.Arg(0))
	}
	opts.projects = projects
	if opts.create && (opts.appID != "" || opts.keyFile != "") {
		return errors.New("credential: --create registers a new GitHub App, it takes no --app-id or --key")
	}
	for _, pattern := range opts.projects {
		if _, err := path.Match(pattern, ""); err != nil {
			return fmt.Errorf("credential: --project %s: %w", pattern, err)
		}
	}
	if opts.keyFile != "" && !strings.HasPrefix(opts.keyFile, "~/") {
		if opts.keyFile, err = filepath.Abs(opts.keyFile); err != nil {
			return err
		}
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	p, err := newProject()
	if err != nil {
		return err
	}
	f, ok := forge.Remote(p.Workspace, kind, *host, p.Settings)
	switch {
	case !ok && *host != "":
		return fmt.Errorf("credential: %s has no git remote on %s, or %s is not a %s host", p.Workspace, *host, *host, kind)
	case !ok:
		return fmt.Errorf("credential: %s has no git remote that can be on a %s host", p.Workspace, kind)
	}
	fc := forge.NewClient(p.Settings, home, p.Workspace)
	if p.Settings.GitLabFor(f.Host) != nil || p.Settings.GitHubFor(f.Host) != nil {
		return checkExisting(ctx, fc, f, opts, home, out)
	}

	switch kind {
	case forge.GitLab:
		c := config.GitLab{Host: f.Host, TokenCommand: opts.tokenCommand, Projects: opts.projects}
		if c.TokenCommand == "" {
			c.TokenCommand = "glab config get token --host " + f.Host
		}
		if len(c.Projects) > 0 && !c.Allows(f.Project) {
			return fmt.Errorf("credential: %s matches no --project pattern", f.Project)
		}
		if err := fc.CheckGitLab(ctx, f, c); err != nil {
			return err
		}
		err = config.AddGitLab(home, c)
	case forge.GitHub:
		if opts.create {
			return createGitHubApp(ctx, fc, f, home, out)
		}
		if opts.appID == "" || opts.keyFile == "" {
			return errors.New("credential: github needs --create, or --app-id and --key, see devc help credential")
		}
		app := config.GitHub{Host: f.Host, AppID: opts.appID, PrivateKeyFile: opts.keyFile}
		if err := fc.CheckGitHub(ctx, f, app); err != nil {
			return err
		}
		err = config.AddGitHub(home, app)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "Added the %s credential for %s to %s\n", kind, f.Host, config.Path(home))
	return err
}

// checkExisting checks the credential the settings have for the forge's
// host, which devc credential keeps, against the forge's repository and
// reports to out that it covers it. The --project patterns a GitLab
// credential lacks are added to it once it passes the check with them. It
// fails when the credential does not cover the repository, naming what to
// change, or when opts ask for another credential.
func checkExisting(ctx context.Context, fc *forge.Client, f forge.Forge, opts credentialOptions, home string, out io.Writer) error {
	file := config.Path(home)
	var name string
	var other bool
	var added []string
	var checkErr error
	if app := fc.Settings.GitHubFor(f.Host); app != nil {
		name = "GitHub App " + app.AppID
		other = opts.appID != "" && opts.appID != app.AppID ||
			opts.keyFile != "" && config.ExpandHome(opts.keyFile, home) != config.ExpandHome(app.PrivateKeyFile, home)
		checkErr = fc.CheckGitHub(ctx, f, *app)
	} else {
		c := *fc.Settings.GitLabFor(f.Host)
		name = "gitlab credential"
		other = opts.tokenCommand != "" && opts.tokenCommand != c.TokenCommand
		for _, pattern := range opts.projects {
			if !slices.Contains(c.Projects, pattern) && !slices.Contains(added, pattern) {
				added = append(added, pattern)
			}
		}
		c.Projects = append(slices.Clone(c.Projects), added...)
		switch {
		case !c.Allows(f.Project) && len(added) > 0:
			checkErr = fmt.Errorf("%s would match none of its projects with %s; add a pattern matching it too", f.Project, strings.Join(added, ", "))
		case !c.Allows(f.Project):
			checkErr = fmt.Errorf("%s matches none of its projects; add a pattern matching it", f.Project)
		default:
			checkErr = fc.CheckGitLab(ctx, f, c)
		}
	}

	var errs []error
	if checkErr != nil {
		errs = append(errs, fmt.Errorf("credential: the %s for %s in %s does not cover %s: %w", name, f.Host, file, f.Project, checkErr))
	} else if err := addProjects(home, f.Host, added, out); err != nil {
		errs = append(errs, err)
	} else if _, err := fmt.Fprintf(out, "The %s for %s in %s covers %s\n", name, f.Host, file, f.Project); err != nil {
		errs = append(errs, err)
	}
	if other {
		errs = append(errs, fmt.Errorf("credential: %s keeps its %s for %s; edit the file to use another", file, name, f.Host))
	}
	return errors.Join(errs...)
}

// addProjects adds the patterns, if any, to the projects of the GitLab
// credential for host in the settings and reports them to out.
func addProjects(home, host string, patterns []string, out io.Writer) error {
	if len(patterns) == 0 {
		return nil
	}
	if err := config.AddGitLabProjects(home, host, patterns); err != nil {
		return fmt.Errorf("credential: %w", err)
	}
	_, err := fmt.Fprintf(out, "Added the projects patterns %s to the gitlab credential for %s in %s\n",
		strings.Join(patterns, ", "), host, config.Path(home))
	return err
}

// installCheckInterval is how often createGitHubApp checks whether the App
// it registered is installed on the repository.
const installCheckInterval = 5 * time.Second

// createGitHubApp registers a GitHub App on the owner of the forge's
// repository, saves its private key, adds it to the settings and waits
// until it is installed on the repository. The browser is sent to the
// App's install page with the repository selected when its ID is found.
func createGitHubApp(ctx context.Context, fc *forge.Client, f forge.Forge, home string, out io.Writer) error {
	owner, _, _ := strings.Cut(f.Project, "/")
	account, err := fc.LookupAccount(ctx, f.Host, owner)
	if err != nil {
		return err
	}
	repositoryID, err := fc.RepositoryID(ctx, f)
	if err != nil {
		fmt.Fprintf(os.Stderr, "devc: %v; select %s on the install page\n", err, f.Project)
	}
	registered, err := fc.RegisterGitHubApp(ctx, f.Host, account, repositoryID, out)
	if registered == nil {
		return err
	}
	keyFile, keyErr := config.WriteKey(home, "github-app-"+registered.Slug+".pem", []byte(registered.PEM))
	if keyErr != nil {
		return errors.Join(err, fmt.Errorf("save the private key of GitHub App %s, generate a new one on its settings page: %w", registered.HTMLURL, keyErr))
	}
	if err != nil {
		return fmt.Errorf("%w; its private key is in %s", err, keyFile)
	}
	app := config.GitHub{Host: f.Host, AppID: strconv.Itoa(registered.ID), PrivateKeyFile: keyFile}
	if err := config.AddGitHub(home, app); err != nil {
		return fmt.Errorf("%w; the private key of GitHub App %s is in %s", err, registered.HTMLURL, keyFile)
	}
	fmt.Fprintf(out, "Added GitHub App %s to %s, with its private key in %s\n", registered.Slug, config.Path(home), keyFile)
	fmt.Fprintf(out, "Waiting for it to be installed on %s, from %s\n", f.Project, registered.InstallURL)
	if err := fc.WaitForInstallation(ctx, f, app, installCheckInterval); err != nil {
		return err
	}
	if err := fc.CheckGitHub(ctx, f, app); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "GitHub App %s is installed on %s\n", registered.Slug, f.Project)
	return err
}
