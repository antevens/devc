// Command devc creates, starts and attaches to devcontainers for the current
// repository and runs a shell or Claude Code in them.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime/debug"

	"github.com/antevens/devc/internal/config"
	"github.com/antevens/devc/internal/dockershim"
	"github.com/antevens/devc/internal/project"
)

// version is set with -ldflags "-X main.version=...".
var version string

const usage = `Usage: devc [--no-history] [--no-sysbox] <command> [args...]
       devc --help | --version

Commands:
  up, start   Create and start the devcontainer
  shell [cmd] Open a login shell (or run cmd) in the devcontainer, starting it if needed
  claude      Run claude in the devcontainer, starting it if needed
  remote      Run claude remote-control in the devcontainer, so sessions in the
              project can be started from the Claude apps
  update      Recreate the devcontainer without image cache, applying config
              changes and installing the latest feature versions such as claude.
              A .devcontainer/devcontainer.json created by init is replaced
              with the shared config unless it has been modified
  rebuild     Recreate the devcontainer, reusing cached image layers
  stop, down  Stop the devcontainer
  rm [-y] [name|id...]
              Remove the given devcontainers, or the workspace's after
              confirmation (-y skips it), and revoke their repository tokens.
              Docker Compose projects are removed with their networks, and
              workspaces left without a devcontainer with their Claude
              session volume
  init        Copy the shared config into .devcontainer/ for per-repo customisation
  credential gitlab|github [options]
              Add the credential devc creates repository tokens with for a
              host of the workspace's git remotes, see devc help credential
  review, pr, mr [ID]
              List the open pull and merge requests of the workspace's
              repositories that request your review or that you authored or,
              with an ID, #N on GitHub or !N on GitLab, review that one in
              claude, or work on it when it is yours, resuming its earlier
              session
  ls          List all devcontainers
  completion  Print the bash completion script, load with:
              source <(devc completion bash)

Options:
  --no-history   Don't share bash history with the host
  --no-sysbox    Create containers with Docker's default runtime even when
                 sysbox is installed
  -h, --help     Show this help
  -V, --version  Show the devc version

The workspace is the git top-level of the current directory, or the current
directory outside a git repository. Repositories without their own
devcontainer.json use the shared config, set DEVC_CONFIG to use another one.

When Docker has the sysbox runtime, containers are created with it: they
can run docker and kind without host privileges, and root in them is an
unprivileged user on the host.

Your git config, Claude Code settings, credentials and ~/.ai preferences are
copied into the container. Your bash history is readable in the container's
shells and the commands typed there are appended to it, without the
container having access to the history file. When claude is started by devc
your Claude settings and instructions take precedence over the project's.
Claude sessions, with their checkpoints, plans and memory, are kept in a
Docker volume for each workspace, so they can be resumed after update and
rebuild.

GitHub and GitLab repositories get gh or glab installed and, when configured
in ~/.config/devc/config.json, a token limited to the workspace's
repositories, see devc help credential.
`

// commands lists the devc commands.
var commands = []string{"up", "start", "shell", "claude", "remote", "update", "rebuild", "stop", "down", "rm", "init", "credential", "review", "pr", "mr", "ls", "completion", "help"}

func main() {
	// devc runs as the devcontainer CLI's docker to replace bind mounts of
	// the home directory with copies and create containers with sysbox; see
	// package dockershim.
	if docker := os.Getenv(dockershim.Env); docker != "" {
		err := dockershim.Exec(docker, os.Args[1:])
		fmt.Fprintf(os.Stderr, "devc: run %s: %v\n", docker, err)
		os.Exit(127)
	}
	os.Exit(run(context.Background(), os.Args[1:]))
}

// run executes a devc command and returns the process exit code.
func run(ctx context.Context, args []string) int {
	history, useSysbox := true, true
options:
	for ; len(args) > 0; args = args[1:] {
		switch args[0] {
		case "--no-history":
			history = false
		case "--no-sysbox":
			useSysbox = false
		default:
			break options
		}
	}
	command := ""
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}

	switch command {
	case "", "-h", "--help", "help":
		return report(help(os.Stdout, args))
	case "-V", "--version":
		fmt.Printf("devc %s\n", versionString())
		return 0
	case "completion":
		return report(completion(os.Stdout, args))
	case "ls":
		return report(project.List(ctx))
	case "rm":
		return report(remove(ctx, args, os.Stdin))
	case "credential":
		return report(credential(ctx, args, os.Stdout))
	}

	p, err := newProject()
	if err != nil {
		return report(err)
	}
	p.History = history
	p.Sysbox = useSysbox

	switch command {
	case "up", "start":
		return report(p.Up(ctx, args...))
	case "shell":
		if len(args) == 0 {
			args = project.LoginShell
		}
		return report(p.Session(ctx, args))
	case "claude":
		return report(p.Session(ctx, p.Command(args)))
	case "remote":
		return report(p.Session(ctx, p.RemoteCommand(args)))
	case "update":
		replaced, err := p.ConfigCopy().Refresh()
		switch {
		case errors.Is(err, config.ErrLocalChanges):
			fmt.Fprintf(os.Stderr, "devc: %v\n", err)
		case err != nil:
			return report(err)
		case replaced:
			fmt.Printf("Updated %s from %s\n", p.ConfigCopy().Path(), p.SharedConfig)
		}
		return report(p.Up(ctx, append([]string{"--remove-existing-container", "--build-no-cache"}, args...)...))
	case "rebuild":
		return report(p.Up(ctx, append([]string{"--remove-existing-container"}, args...)...))
	case "stop", "down":
		targets, err := p.Devcontainers(false)
		if err != nil {
			return report(err)
		}
		if len(targets) == 0 {
			fmt.Fprintf(os.Stderr, "devc: no running devcontainer for %s\n", p.Workspace)
			return 0
		}
		return report(project.Stop(ctx, targets, os.Stdout))
	case "review", "pr", "mr":
		return report(review(ctx, p, args, os.Stdout))
	case "init":
		if err := p.ConfigCopy().Init(); err != nil {
			return report(err)
		}
		fmt.Printf("Created %s\n", p.ConfigCopy().Path())
		return 0
	default:
		fmt.Fprintf(os.Stderr, "devc: unknown command: %s\n", command)
		fmt.Fprint(os.Stderr, usage)
		return 1
	}
}

// help writes the usage or, for a command in args, the command's help.
func help(w io.Writer, args []string) error {
	text := usage
	if len(args) > 0 {
		switch args[0] {
		case "credential":
			text = credentialUsage
		default:
			return fmt.Errorf("help: no help for %s, see devc help", args[0])
		}
	}
	_, err := fmt.Fprint(w, text)
	return err
}

// newProject returns the project of the current directory.
func newProject() (*project.Project, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	shared, created, err := config.Shared(home)
	if err != nil {
		return nil, err
	}
	if created {
		fmt.Fprintf(os.Stderr, "devc: created the shared config %s\n", shared)
	}
	s, err := config.Load(home)
	if err != nil {
		return nil, err
	}
	return project.New(home, shared, s)
}

// versionString returns the version set at build time, or the module
// version for go install builds.
func versionString() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

// report prints err to stderr and returns its exit code. A failed child
// process returned as is, such as the session's command, keeps its exit
// code without a message; wrapped in an error giving context it is printed.
func report(err error) int {
	if err == nil {
		return 0
	}
	if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() > 0 {
		return exitErr.ExitCode()
	}
	if errors.Is(err, errNotConfirmed) {
		return 1
	}
	fmt.Fprintf(os.Stderr, "devc: %v\n", err)
	return 1
}
