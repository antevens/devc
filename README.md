# devc

Create, start and attach to devcontainers for the current git repository, and run
a shell or Claude Code inside them.

Your git config, Claude Code settings, credentials, and `~/.ai` preferences
are copied into every container, and your bash history is shared with it
without the container having access to the history file. When claude is
started by devc your Claude settings and instructions take precedence over
the project's.

## Requirements

### Running devc

- Docker
- The [devcontainer CLI](https://github.com/devcontainers/cli), which needs
  Node.js: `npm install -g @devcontainers/cli`
- git

Optional:

- `xclip`, `xsel` or `wl-clipboard`, to copy from containers to the
  clipboard, see [Clipboard](#clipboard)
- Linux: [sysbox](https://github.com/nestybox/sysbox), to run
  docker-in-docker and kind without host privileges, see [Sysbox](#sysbox)
- [glab](https://gitlab.com/gitlab-org/cli), for the default token command
  of `devc credential gitlab`; any command printing a token with the `api`
  scope can replace it
- [gh](https://cli.github.com), for `devc credential github --create` to
  select a private repository on the App's install page; without it, select
  the repository there yourself
- A browser on the same host, for `devc credential github --create`

gh and glab are optional on the host only: devc installs them in containers
from their release archives, verified against their published checksums,
and creates tokens and lists pull and merge requests with the GitHub and
GitLab APIs.

### Building devc

Only for `go install` or a checkout:

- Go 1.26
- git and make, for `make`
- shellcheck, for `make` and `make lint`; staticcheck is run with `go run`,
  which downloads it

## Install

Download the latest [release](https://github.com/antevens/devc/releases) for
your platform, check it against the release's checksums and install it to
`~/.local/bin`:

```bash
version="$(curl -fsSLo /dev/null -w '%{url_effective}' https://github.com/antevens/devc/releases/latest)"
version="${version##*/}"
platform=linux_amd64  # or linux_arm64, darwin_amd64, darwin_arm64
archive="devc_${version}_${platform}"
base="https://github.com/antevens/devc/releases/download/${version}"
curl -fsSLO "${base}/${archive}.tar.gz" -O "${base}/checksums.txt"
grep " ${archive}.tar.gz\$" checksums.txt | sha256sum --check  # macOS: shasum -a 256 --check
tar -xzf "${archive}.tar.gz"
mkdir -p ~/.local/bin
install -m 0755 "${archive}/devc" ~/.local/bin/devc
```

Or build the newest commit of the main branch with Go:

```bash
go install github.com/antevens/devc/cmd/devc@latest
```

Or build a checkout and install it to `~/.local/bin`:

```bash
make install
```

Then load the bash completion, and add the line to `~/.bashrc`:

```bash
source <(devc completion bash)
```

## Usage

```text
devc up | start    Create and start the devcontainer
devc shell [cmd]   Open a login shell (or run cmd), starting the container if needed
devc claude [args] Run claude, starting the container if needed
devc remote [args] Run claude remote-control, so the Claude apps can start sessions
                   in the project
devc update        Recreate without image cache, picking up config changes and the
                   latest feature versions such as claude
devc rebuild       Recreate, reusing cached image layers
devc stop | down   Stop the devcontainer
devc rm [-y] [name|id...]
                   Remove the given devcontainers, or the workspace's after
                   confirmation, and revoke their repository tokens
                   and the Claude session volume of workspaces left without
                   a devcontainer
devc init          Copy the shared config into .devcontainer/ to customise it
devc credential gitlab|github [options]
                   Add the credential repository tokens are created with for a
                   host of the workspace's git remotes, see devc help credential
devc review | pr | mr [ID]
                   List the open pull and merge requests requesting your review
                   or authored by you, or review the one of ID, #N on GitHub or
                   !N on GitLab, in claude, or work on it when it is yours
devc ls            List all devcontainers with their IDs and names

devc --no-history <command>
                   Run the command without sharing bash history with the host
devc --no-sysbox <command>
                   Create containers with Docker's default runtime even when
                   sysbox is installed
```

The workspace is the git top-level of the current directory. Outside a git
repository it is the nearest directory with a devcontainer config or
devcontainer, else the current directory. Repositories
with a `.devcontainer/devcontainer.json` or `.devcontainer.json` use it
unchanged. Others use the shared config at
`~/.config/devcontainer/devcontainer.json` (or `$DEVC_CONFIG`), created on
first use. A config copied by `devc init` is replaced by `devc update` with
the latest shared config, unless you have edited it.

## Removing devcontainers

`devc rm` without arguments shows the workspace's devcontainers and asks for
confirmation. It needs a terminal for the prompt, or `-y` to skip it.
`devc rm` with names or IDs, full or short as listed by `devc ls` or
`docker ps`, removes those devcontainers without asking. Containers that are
not devcontainers are refused.

For Docker Compose configs the other containers and the networks of the
Compose project are removed too. The project's named volumes are kept.
`devc stop` stops the whole Compose project.

Once a workspace has no devcontainer left, its
[Claude session volume](#claude-sessions) is removed too.

## Sysbox

Features such as docker-in-docker run the container privileged: root in it,
which the remote user usually reaches with `sudo`, is root on the host. When
Docker has the [sysbox](https://github.com/nestybox/sysbox) runtime, devc
creates containers with it instead. Sysbox gives the container what nested
containers need, such as running docker and kind, inside a user namespace,
so root in the container is an unprivileged user on the host.

The devcontainer CLI has no option for the runtime, so devc passes itself as
the CLI's docker executable. It adds `--runtime=sysbox-runc` to the
`docker run` that creates the container and removes `--privileged`, and runs
every other docker command unchanged. A config that chooses a runtime in
`runArgs` keeps it.

- Install sysbox on the host once; devc detects it with `docker info`.
- The runtime is chosen when a container is created: run `devc rebuild` for
  containers created before.
- Docker Compose configs are created by `docker compose` and keep Docker's
  default runtime.
- `--no-sysbox` creates the container with Docker's default runtime.

Whenever a container runs privileged outside sysbox, devc warns at the start
of each session.

## Tools in every devcontainer

`bash`, `vim` and `shellcheck` are installed in each devcontainer that lacks
them, with the container's package manager: apt, apk, dnf, microdnf, yum,
zypper or pacman.

## Compatibility with repository configs

devc never edits a repository's devcontainer.json. Everything it adds is
passed to the devcontainer CLI or copied into the running container:

- `--additional-features` installs claude (and Node.js, which it needs) when
  the config has no claude-code feature. Features the config already has
  keep their options.
- `--mount` mounts the workspace's
  [Claude session volume](#claude-sessions).
- Files are copied into the remote user's home directory, whichever user
  and image the config uses.
- The workspace's `initializeCommand` is not run. The devcontainer CLI runs
  it on the host, and the container can write to the workspace, and with it
  to the config. devc passes the CLI a copy of the config without it with
  `--override-config` and prints the command it left out. The CLI still
  resolves relative paths, the lockfile and the container from the original
  config. Run anything the project needs on the host yourself.
- devc selects the config itself, so `devc up`, `devc update` and
  `devc rebuild` refuse the devcontainer CLI's `--workspace-folder`,
  `--config` and `--override-config` options.

## Mounts of your home directory

A config, or a feature it uses, can bind-mount files of your home directory
such as `~/.claude`, `~/.m2/repository` or a shell history file, giving the
container write access to them. devc replaces every bind mount whose source
is a hidden entry of your home directory, or inside one, with a copy:

- devc runs as the devcontainer CLI's docker. It removes those mounts from
  the `docker run` that creates the container and lists them in the
  container's `devc.copied-mounts` label. Every other docker command runs
  unchanged.
- Once the container is created, and before its lifecycle commands run,
  devc copies each source that exists on the host to the mount's target,
  owned by the remote user. Sources missing on the host are skipped.
- Sources devc shares anyway, `~/.claude`, `~/.claude.json`, `~/.ai`,
  `~/.gitconfig` and `~/.docker`, are copied as described under
  [Shared files](#shared-files): per-machine Claude state stays on the host,
  and git credential helpers and docker upload credentials are left out.
- Changes made in the container stay in the container, apart from those
  to your Claude and AI configuration, which devc offers to save when a
  session ends: see
  [Saving configuration changes](#saving-configuration-changes).

The workspace folder and mounts from outside your home directory stay
mounted. devc never creates files or directories on the host for a mount:
when such a mount's source is missing, devc stops before the container is
created and names it. Files are never copied into a path the container
bind mounts, as a bind mount writes through to the host. Volumes, such as
one a config mounts at `~/.claude`, get the shared files like the rest of
the container.

## Shared files

Copied into the container's home directory with symlinks followed, so
dotfiles kept in another directory work:

| Host | Notes |
| --- | --- |
| `~/.claude` | Settings, CLAUDE.md, agents, commands, skills, plugins and credentials. Session state such as `projects/`, `todos/` and `history.jsonl` stays per machine, as do the skills and plugins Claude Code syncs from claude.ai, in `skills/synced/` and `plugins/synced/`, and the old versions it moves to `.trash/`. |
| `~/.claude.json` | Account and MCP server config. |
| `~/.ai` | AI preferences. |
| `~/.gitconfig` | The `credential` and `credential "<url>"` sections are removed: their helpers would answer for the host's credential stores, and a `store` helper would keep a copy of every token git uses. Not copied when git cannot read it. |
| `~/.docker/config.json` | Registries whose name contains `upload` are removed and the file is read-only, leaving pull access only. |
| `microk8s config` | Merged into `~/.kube/config` when microk8s is installed and running on the host. The host's `~/.kube/config` is not copied. `microk8s` must be in devc's `PATH` and `microk8s config` must run without sudo, which needs the user in the `microk8s` group; when it fails, devc warns with its message. Other clusters in it are kept, as is the current context, so a kind cluster in the container stays the default. Merging needs `kubectl` in the container; without it the file is only written when there is none. |

## Shell history

Your `~/.bash_history` is readable in the shells of `devc shell` sessions,
and the commands typed in them are appended to it. The host file is never
mounted, so the container cannot truncate, edit or replace it:

- When a session starts, devc copies the host history into the container.
  Shells read the copy at their first prompt, after their rc files have run.
- The container's shells write their history to
  `~/.local/state/devc/bash_history` in the container.
- When a session starts and when it ends, devc appends those commands to
  `~/.bash_history` on the host and empties the container's file. It only
  appends, in one write, and leaves out lines with control characters or
  invalid UTF-8, and anything over 1 MiB per merge.
- devc does not create `~/.bash_history` on the host. While there is none,
  the container keeps its history.

Run devc with `--no-history` to leave the container's shell history alone.

## Saving configuration changes

While a devc session runs, files of `~/.claude` and `~/.ai` that change on
the host are copied into the container. Files that did not change on the
host keep the changes made to them in the container. Sync errors are logged
to `~/.local/state/devc/devc.log`.

When a `devc shell`, `devc claude`, `devc remote` or `devc review` session
ends, devc compares your Claude and AI configuration in the container with
the host:

- `~/.claude/settings.json`, `~/.claude/CLAUDE.md` and
  `~/.claude/keybindings.json`
- `~/.claude/agents`, `commands`, `hooks`, `output-styles` and `skills`,
  apart from the skills Claude Code syncs from claude.ai
- `~/.ai`

It lists the files that differ, then for each shows a diff from the host's
version to the container's and asks whether to save it on the host, or, for
a file deleted in the container, whether to remove it from the host. Nothing
is written without a yes: these files can add hooks and instructions that
run on the host.

| Answer | Effect |
| --- | --- |
| `y` | Save or remove this file |
| `n`, or Enter | Leave this file as it is on the host |
| `a` | Save or remove this file and every file after it, without showing their diffs |
| `d` | Leave this file and every file after it as they are on the host |

Files are offered in order of their path, so `~/.claude/hooks` and
`~/.claude/settings.json` come before the files of `~/.claude/skills`.

- Saving replaces the file at the end of its symlinks, so dotfiles kept in
  another directory are updated, and keeps its permissions. New files get
  the container's permissions without write access for group and others.
- Control characters and Unicode format characters, such as bidirectional
  overrides, are shown escaped in file names and contents, so the diff and
  the questions show exactly what is written.
- Files over 1 MiB, and entries that are not regular files in the
  container such as symlinks, are named but not shown or saved.
- The offer needs a terminal on stdin and stdout, and `diff` on the host.
- The next session copies the host's files into the container again,
  replacing changes you did not save. Files that exist only in the
  container stay, and are offered again.
- `~/.claude.json`, which holds Claude's state along with its MCP servers,
  and `~/.gitconfig` are not compared.

## Claude sessions

Claude Code keeps its sessions in `~/.claude` in the container: transcripts
and memory in `projects/`, checkpoints in `file-history/`, and `plans/`,
`todos/` and `tasks/`. devc keeps these directories in a Docker volume for
each workspace, so `claude --continue` and `claude --resume` find the
sessions after `devc update` and `devc rebuild`:

- devc creates the volume `devc-claude-<folder>-<hash>`, labelled
  `devc.workspace` with the workspace folder, and mounts it at
  `/var/lib/devc/claude` with the devcontainer CLI's `--mount`.
- When a session starts, devc links those directories of `~/.claude` to the
  volume. A directory written before it was linked is moved into the volume.
- The volume is owned by the remote user and stays on the Docker host; the
  sessions are not copied to the host's `~/.claude`.
- `devc rm` removes the volume once the workspace has no devcontainer left.
- A container created without the volume warns at the start of each
  session; `devc rebuild` recreates it with the volume.
- A config that mounts `~/.claude`, with a bind mount or a volume, keeps
  the sessions in its own mount.

## Claude settings precedence

Claude Code ranks settings, highest first: managed, command line, local
project, shared project, user. Copied into the container, your
`~/.claude/settings.json` would rank below the project's, so devc also passes
it with `--settings`, which ranks above both project scopes. Your values win
where both set the same key. Lists such as permission rules and hooks are
merged from every scope, so the project's additions still apply.

CLAUDE.md files have no precedence order, so devc appends a system prompt
telling claude to prefer `~/.claude/CLAUDE.md` over the project's
instructions where they conflict.

Both flags are added by `devc claude` and by a `claude` shell function
installed in `/etc/profile.d` for login shells started with `devc shell`.

The settings passed this way also add a Stop hook that appends each claude
response to `.claude.log` in the working directory.

Sessions set `CLAUDE_CODE_SCROLL_SPEED`, the lines claude scrolls per mouse
wheel step in fullscreen mode, to 12 unless the container environment already
sets it.

## Clipboard

Programs in the container have no access to the host clipboard. They copy
with OSC 52 escape sequences instead: claude does when you select text or
run `/copy`, and so do tmux and neovim when configured to. devc runs sessions
on a pseudo-terminal of its own, removes these sequences from the output and
writes their text to both the host clipboard and the primary selection pasted
with the middle mouse button. It uses `xclip` or `xsel` on X11 and on Wayland
sessions with XWayland, and `wl-copy` on Wayland sessions without it, so
copying works in GNOME, KDE, XFCE and other desktops whether or not the
terminal supports OSC 52. When the host has a display but none of these
tools, each session warns and suggests installing one with the host's package
manager. Errors are logged to `~/.local/state/devc/devc.log`.

The container can write the clipboard but not read it. Paste into the
container with the terminal: Ctrl+Shift+V, or Shift and the middle mouse
button while claude has the mouse. Claude's own middle-click and image paste
read the clipboard and do not work.

Copying needs a Linux host with an X11 or Wayland display and a terminal on
both stdin and stdout. Otherwise the sequences pass through to the terminal
unchanged.

## devc config

Optional settings live in `~/.config/devc/config.json`. `devc credential`
adds GitLab and GitHub entries to it, see [GitHub and GitLab](#github-and-gitlab):

```json
{
  "remote_control": true,
  "gitlab": [
    {"host": "gitlab.com", "token_command": "pass show gitlab/devc", "projects": ["group/*"]}
  ],
  "github": [
    {"host": "github.com", "app_id": "123456", "private_key_file": "~/.config/devc/github-app.pem"}
  ]
}
```

## GitHub and GitLab

devc looks at the workspace's git remotes (origin first) and for `.github`,
`.gitlab-ci.yml` or `.gitlab`. For each forge found it installs the CLI, `gh`
or `glab`, in the container if missing, from the official release archive
verified against its published checksums and cached in `~/.cache/devc`.

With a credential configured for the remote's host, devc also gives the
container a token limited to the workspace's repositories. The credential
that creates these tokens is only used on the host and is never copied into
the container. When a session starts, and on `devc up`, devc names each
repository of the workspace's git remotes that gets no token for lack of a
credential.

`devc credential` adds the credential for the host of one of the workspace's
git remotes to the settings, after checking it against the remote's
repository:

```bash
devc credential gitlab [--host HOST] [--token-command CMD] [--project PATTERN]...
devc credential github [--host HOST] --create
devc credential github [--host HOST] --app-id ID --key FILE
```

- Without `--host`, the host is that of the first remote, origin first, on a
  known host of the forge, else the first on a host of no known forge. GitLab
  hosts without `gitlab` in their name are only known with an entry.
- For GitLab, `--token-command` defaults to
  `glab config get token --host HOST`, which prints the token `glab` is
  logged in with. devc runs the command and checks that the token has the
  `api` scope and can read the workspace's project. `--project` adds a
  `projects` pattern and can be repeated.
- For GitHub, `--create` registers a new App, see below. With `--app-id`
  and `--key`, devc checks that the App is installed on the workspace's
  repository with the Contents and Pull requests permissions set to write.
- The directory is created with mode 700 and the file written with mode
  600. Other settings in it are kept, its formatting is not.
- When the file has a credential for the host, it is kept, and `devc
  credential` checks it against the workspace's repository instead, with or
  without `--create`. It reports that the credential covers the repository,
  or what to change: the page adding the repository to the GitHub App's
  installation, a `projects` pattern the project does not match, or a token
  the token command no longer prints. Options asking for another credential
  fail, as the file keeps one credential per host.

- **GitLab**: `token_command` prints a token with the `api` scope. devc
  uses it to create a
  [fine-grained personal access token](https://docs.gitlab.com/auth/tokens/fine_grained_access_tokens/)
  of its user, which needs GitLab 19.6 or later. The token is valid for 7
  days and replaced 2 days before it expires. On the workspace's projects it
  can clone and push, create commits, branches and merge requests, update
  and comment on merge requests and issues, and run, cancel and read
  pipelines, jobs, job logs and artifacts. It cannot approve or merge merge
  requests, play or retry jobs, delete anything or change settings, members
  or CI variables. Outside those projects it can only read its own user,
  look users up by username, as `glab` does for reviewers and assignees, and
  read the GitLab version. devc checks the permissions GitLab reports for a
  new token and revokes it if they differ from the requested ones. It
  checks the token when a session starts and every 5 minutes while it runs,
  and replaces it if GitLab rejects it.

  Without `projects`, the token covers the workspace's project only. With
  `projects`, a list of [`path.Match`](https://pkg.go.dev/path#Match)
  patterns such as `group/*`, the workspace's project must match one of
  them, and the projects of its submodules that match are covered too:
  those in `.gitmodules` and, recursively, in submodules already checked
  out. The container can change the workspace's git remotes and
  `.gitmodules`, so `projects` bounds which projects it can get a token
  for. A submodule project GitLab does not find for the credential's user is
  left out with a warning.
- **GitHub**: GitHub has no API for creating personal access tokens, or a
  narrower token from the one `gh` is logged in with, so the credential is a
  GitHub App, registered once on the account or organization owning the
  repositories.

  `devc credential github --create` registers it with GitHub's
  [manifest flow](https://docs.github.com/en/apps/sharing-github-apps/registering-a-github-app-from-a-manifest)
  on the owner of the workspace's repository:

  1. devc prints a local address, `http://127.0.0.1:PORT/...`, to open in a
     browser on the same host, logged in to GitHub. Its page sends GitHub
     the App's settings: no webhook, only installable on the owner, and the
     Contents and Pull requests repository permissions set to read and
     write. The address and the state GitHub sends back are random, so other
     pages and local users cannot complete the registration.
  2. Create the App on GitHub, under the suggested name or another one,
     unique on the host. Registering an App on an organization takes an
     organization owner or GitHub App manager.
  3. GitHub sends the browser back to devc, which gets the App's ID and
     private key, saves the key as `~/.config/devc/github-app-NAME.pem` with
     mode 600 and adds the App to the settings.
  4. devc sends the browser on to the App's
     [install page](https://docs.github.com/en/apps/creating-github-apps/about-creating-github-apps/migrating-oauth-apps-to-github-apps)
     with the owner chosen and the repository selected; click Install. devc
     finds the repository's ID without logging in when the repository is
     public, else with `gh` when it is logged in to the host. Otherwise the
     page selects all repositories: choose "Only select repositories" and the
     repository, or keep all of them. On GitHub Enterprise Server the browser
     goes to the App's page instead.
  5. devc waits until the App is installed on the repository and checks its
     permissions there.

  To register it by hand instead:

  1. Open the
     [pre-filled registration page](https://github.com/settings/apps/new?public=false&webhook_active=false&contents=write&pull_requests=write),
     which turns the webhook off and sets the Contents and Pull requests
     repository permissions to read and write. For an organization, replace
     `settings/` with `organizations/ORG/settings/` in its URL. On GitHub
     Enterprise Server, replace `github.com` with its host.
  2. Enter a name, unique on the host, and a homepage URL, keep "Only on this
     account" and create the App. It can then only be installed on the
     account that registered it.
  3. Note the App ID shown on the App's page, generate a private key, and
     save the downloaded file with mode 600, such as
     `~/.config/devc/github-app.pem`.
  4. Click **Install App** and install it on the account, on all repositories
     or only selected ones. Repositories are added to an installation on its
     settings page. When the App is missing from a repository, devc names the
     page to install it or add the repository on.

  Then run `devc credential github --app-id ID --key FILE` in the workspace.

  devc mints installation tokens limited to the workspace's repository, not
  its submodules, with those two permissions, whatever the installation
  covers. They last an hour and are renewed while a session runs. Pushing
  changes to `.github/workflows` needs the Workflows permission, which is not
  requested.

In the container git uses the token through a credential helper for the
token's host, and SSH remotes of the host are rewritten to HTTPS, as SSH keys
are not shared. `gh` reads the token from `~/.config/gh/hosts.yml` and `glab`
from `~/.config/glab-cli/config.yml`, so shells that are already open use
renewed tokens. devc replaces both files when a token changes; settings saved
in them in the container do not last.

A replaced token is revoked once its replacement is in the container, and
GitLab project access tokens made by earlier devc versions are replaced at
the next session. When a token cannot be renewed, the container keeps the
current one until it expires, unless it covers a project the settings no
longer allow. The error is shown when a session starts and logged to
`~/.local/state/devc/devc.log` while it runs. Sessions of one workspace renew
its tokens one at a time, so each repository has a single token. `devc rm`
revokes the workspace's tokens.

## Reviews

`devc review`, or its aliases `devc pr` and `devc mr`, lists the open pull
requests and merge requests of the workspace's repositories that request
your review or that you authored, newest first, on each host of its git
remotes with a credential, see [GitHub and GitLab](#github-and-gitlab).
The ROLE column is `author` for yours and `reviewer` for the others.

- On GitHub, those you authored and those with you among the requested
  reviewers, until you submit a review. GitHub App tokens do not identify a
  person, so you are the `user` of the host's `github` entry or, without
  it, the App's owner when that is a user. Review requests for teams are
  not listed.
- On GitLab, those the credential's user authored or has among the
  reviewers.

Titles and other text from the forge are printed without control
characters, so they cannot drive the terminal.

`devc review ID` runs a session on one in claude in the devcontainer: `#N`
for a GitHub pull request, `!N` for a GitLab merge request, or `N` when the
workspace has a credential for one forge only. It reviews the pull or merge
request, or works on it when you authored it. The session's ID is derived
from the host, repository and number, so `devc review ID` resumes the
earlier session when the workspace's Claude session volume has it, and
starts one otherwise. The session is named `<workspace> review ID`, or
`<workspace> work on ID` for yours.

One devc process at a time runs a review session: `devc review ID` holds a
lock on it in `~/.local/state/devc/reviews` while it runs, so the same review
started in a second terminal fails instead of writing to the same session.
Reviews of other pull or merge requests, and `devc claude` sessions, run
alongside it. The lock does not cover a session resumed from the Claude apps
with Remote Control. `devc rm` removes the locks with the workspace's Claude
session volume.

The first prompt of a review names the pull or merge request, its
branches and head commit, and how to read it with `gh` or `glab` and
`git fetch` without changing the working tree. Its title, description,
comments and code are written by others, so the session reads them as data
instead of receiving them as your instructions. claude is asked not to
push, approve, merge or post anything unless you ask, which the container's
token would allow.

The first prompt of a session on your own pull or merge request names it
the same way, with how to read its comments on lines of code and its CI
status. claude is asked to summarize the unresolved review comments and
failing checks and ask which to address, then to switch to its source
branch, asking first when the working tree has uncommitted changes, and add
commits without rewriting its history. The workspace is shared with the
host, so the switch changes the branch checked out on the host. Comments
are read as data, and claude is asked not to push, merge or post anything
unless you ask.

## Claude apps

`devc remote` runs `claude remote-control` named after the workspace, so new
sessions in the project can be started from the Claude mobile app and
claude.ai/code while it runs. Server mode refuses `--settings`, so these
sessions use Claude's usual settings precedence.

With `"remote_control": true`, `devc claude` also makes each interactive
session available in the apps, named after the workspace. Sessions named
automatically use the workspace name as prefix, not the container's
hostname.

Remote Control requires claude to be logged in with a claude.ai
subscription. API keys and `claude setup-token` tokens are not supported.

## Development

```sh
make          # lint, test and build bin/devc
make test     # go test ./...
make lint     # gofmt, go vet, staticcheck, shellcheck, trailing whitespace
make fmt      # gofmt -s -w .
```

| Path | Contents |
| --- | --- |
| `cmd/devc` | Command line entry point and bash completion |
| `internal/project` | Workspace lifecycle: devcontainer CLI calls, provisioning, sessions and reviews |
| `internal/container` | Container lookup and file extraction through the docker CLI |
| `internal/share` | Files copied from the host home directory, the change watcher and saving configuration changed in the container |
| `internal/claude` | Claude settings overlay and claude command lines |
| `internal/forge` | GitHub and GitLab detection, CLI installs, per-repository tokens, credential checks, GitHub App registration and pull and merge requests |
| `internal/clipboard` | OSC 52 filter and host clipboard writes |
| `internal/terminal` | Pseudo-terminal sessions on Linux |
| `internal/release` | Checksum verified release downloads |
| `internal/config` | devc settings and the shared devcontainer config |
| `internal/assets` | Files installed in containers and their paths |
| `internal/dockershim` | devc as the devcontainer CLI's docker, replacing home directory bind mounts with copies and creating containers with sysbox |
| `internal/sysbox` | Sysbox runtime detection |
| `internal/archive` | Tar archives, in memory or streamed |
| `internal/flock` | Exclusive file locks between devc processes |
| `internal/xdg` | XDG base directories |
