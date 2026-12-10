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
credential is checked against the remote's repository before it is added,
and a credential the file has for the host is not replaced. The directory is
created with mode 700 and the file written with mode 600; other settings in
it are kept, its formatting is not.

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
                       too. Without it tokens cover the workspace's project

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
workspace's git remotes that gets no token for lack of a credential.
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

// credential adds the GitLab or GitHub credential for the host of one of
// the workspace's git remotes to the devc settings, after checking it.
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
	var tokenCommand, appID, keyFile string
	var projects stringList
	var create bool
	switch kind {
	case forge.GitLab:
		flags.StringVar(&tokenCommand, "token-command", "", "")
		flags.Var(&projects, "project", "")
	case forge.GitHub:
		flags.BoolVar(&create, "create", false, "")
		flags.StringVar(&appID, "app-id", "", "")
		flags.StringVar(&keyFile, "key", "", "")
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
	switch {
	case create && (appID != "" || keyFile != ""):
		return errors.New("credential: --create registers a new GitHub App, it takes no --app-id or --key")
	case kind == forge.GitHub && !create && (appID == "" || keyFile == ""):
		return errors.New("credential: github needs --create, or --app-id and --key, see devc help credential")
	}
	for _, pattern := range projects {
		if _, err := path.Match(pattern, ""); err != nil {
			return fmt.Errorf("credential: --project %s: %w", pattern, err)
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
	case p.Settings.GitLabFor(f.Host) != nil || p.Settings.GitHubFor(f.Host) != nil:
		return fmt.Errorf("credential: %s has a credential for %s", config.Path(home), f.Host)
	}

	fc := forge.NewClient(p.Settings, home, p.Workspace)
	switch kind {
	case forge.GitLab:
		c := config.GitLab{Host: f.Host, TokenCommand: tokenCommand, Projects: projects}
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
		if create {
			return createGitHubApp(ctx, fc, f, home, out)
		}
		if !strings.HasPrefix(keyFile, "~/") {
			if keyFile, err = filepath.Abs(keyFile); err != nil {
				return err
			}
		}
		app := config.GitHub{Host: f.Host, AppID: appID, PrivateKeyFile: keyFile}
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
