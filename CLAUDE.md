# devc Development Guide

## Commands

- Lint, test and build: `make`
- Build to `bin/devc`: `make build`
- Install to `~/.local/bin`: `make install`
- Test: `make test`
- Single test: `go test -v -run TestName ./internal/<package>`
- Format: `make fmt`
- Lint: `make lint`

## Layout

- `cmd/devc`: command dispatch, usage and bash completion template
- `internal/project`: workspace lifecycle, provisioning, sessions and
  reviews
- `internal/container`: container lookup and file extraction
- `internal/share`: shared home directory files, the change watcher and
  saving configuration changed in the container
- `internal/claude`: Claude settings overlay, command lines and the
  session state volume
- `internal/forge`: forge detection, gh/glab installs, per-repository tokens,
  credential checks, GitHub App registration and pull and merge requests
- `internal/clipboard`: OSC 52 filter and host clipboard relay
- `internal/terminal`: pseudo-terminal sessions on Linux
- `internal/release`: checksum verified release downloads
- `internal/config`: devc settings, embedded shared devcontainer config
- `internal/assets`: files installed in containers, under `files/`
- `internal/dockershim`: devc as the devcontainer CLI's docker, replacing
  home directory bind mounts with copies and creating containers with
  sysbox
- `internal/sysbox`: sysbox runtime detection
- `internal/archive`: tar archives, in memory or streamed
- `internal/flock`: exclusive file locks between devc processes
- `internal/xdg`: XDG base directories

## Code Style

- `gofmt -s`, `go vet` and staticcheck clean
- Standard library only apart from fsnotify and golang.org/x/term
- Never modify a repository's devcontainer.json; add behaviour with
  devcontainer CLI flags or by copying files into the container
- Never run a workspace config's `initializeCommand`; it runs on the host
  and the container can write the config. `up` passes a copy without it
  with `--override-config`
- Bind mounts of the home directory's hidden entries are replaced by copies
  (`internal/dockershim`); never create files on the host for a config's
  mounts
- Never copy files into a container's bind mount; `Container.extract`
  refuses archives that would. Volumes and tmpfs mounts stay in Docker and
  are copied into like the rest of the container
- The host's `~/.bash_history` is only ever appended to, by devc, with
  validated lines; the container never gets access to it
- Other files reach the host from the container only through
  `share.Changes`: limited to `share.Saved`, listed with escaped names and
  written by `Change.Save` after the user confirms each one, seeing its
  escaped diff, or answers `a` to apply it and all the ones after it
- Credentials that create tokens stay on the host; only per-repository
  tokens are copied into the container
- `scratch/` is ignored by git, the go command and every `make` target;
  never mention or derive names from anything under it in code, tests,
  comments or docs
- Errors to stderr prefixed `devc:`, normal output to stdout
- Shell scripts are files under `internal/assets/files`, embedded with
  `go:embed`, and follow the Google shell style guide: bash, `function`
  keyword definitions, lower case internal variables, upper case environment
  variables, `mapfile` for arrays, and they must pass shellcheck
