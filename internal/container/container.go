// Package container finds devcontainers and copies files into them, using
// the docker CLI.
package container

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path"
	"strconv"
	"strings"
)

// FolderLabel is set by the devcontainer CLI on every container it creates.
const FolderLabel = "devcontainer.local_folder"

// Container is a running devcontainer and the user devcontainer exec runs
// commands as.
type Container struct {
	ID   string
	User string
	Home string
	UID  int
	GID  int
	// Runtime is the OCI runtime the container was created with, empty for
	// the daemon's default.
	Runtime string
	// Privileged reports whether the container runs with host privileges.
	Privileged bool
	// Labels are the container's labels.
	Labels map[string]string
	// mounts are the destinations of the container's mounts of every type.
	mounts []string
	// binds are the destinations of the container's bind mounts.
	binds []string
}

// FindID returns the ID of the workspace's running container, or of any of
// its containers when all is set, empty if there is none.
func FindID(workspace string, all bool) (string, error) {
	args := []string{"ps", "--quiet", "--filter", "label=" + FolderLabel + "=" + workspace}
	if all {
		args = append(args, "--all")
	}
	out, err := exec.Command("docker", args...).Output()
	if err != nil {
		return "", fmt.Errorf("docker ps: %w", err)
	}
	ids := strings.Fields(string(out))
	if len(ids) == 0 {
		return "", nil
	}
	return ids[0], nil
}

// Find returns the workspace's running container, nil if there is none.
func Find(workspace string) (*Container, error) {
	id, err := FindID(workspace, false)
	if err != nil || id == "" {
		return nil, err
	}
	return Inspect(id)
}

// Inspect returns the running container with the given ID.
func Inspect(id string) (*Container, error) {
	out, err := exec.Command("docker", "inspect", id).Output()
	if err != nil {
		return nil, fmt.Errorf("docker inspect %s: %w", id, err)
	}
	var result []struct {
		Config struct {
			User   string
			Labels map[string]string
		}
		HostConfig struct {
			Runtime    string
			Privileged bool
		}
		Mounts []mount
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return nil, fmt.Errorf("parse docker inspect %s: %w", id, err)
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("docker inspect %s: no such container", id)
	}
	c := &Container{
		ID:         id,
		Runtime:    result[0].HostConfig.Runtime,
		Privileged: result[0].HostConfig.Privileged,
		Labels:     result[0].Config.Labels,
	}
	if c.User, err = remoteUser(result[0].Config.Labels["devcontainer.metadata"], result[0].Config.User); err != nil {
		return nil, err
	}
	for _, m := range result[0].Mounts {
		c.mounts = append(c.mounts, m.Destination)
	}
	c.binds = bindDestinations(result[0].Mounts)
	if err := c.lookupUser(); err != nil {
		return nil, err
	}
	return c, nil
}

// mount is the part of a docker inspect mount devc uses.
type mount struct {
	Type        string
	Destination string
}

// bindDestinations returns the destinations of the bind mounts. Volume and
// tmpfs mounts are left out: writing into them does not reach the host.
func bindDestinations(mounts []mount) []string {
	var binds []string
	for _, m := range mounts {
		if m.Type == "bind" {
			binds = append(binds, m.Destination)
		}
	}
	return binds
}

// metadata is the part of an entry of the devcontainer.metadata label naming
// users.
type metadata struct {
	RemoteUser    string `json:"remoteUser"`
	ContainerUser string `json:"containerUser"`
}

// remoteUser returns the user devcontainer exec runs commands as: the last
// remoteUser in the devcontainer metadata label, else the last
// containerUser, else the image user, else root.
func remoteUser(label, imageUser string) (string, error) {
	var entries []metadata
	if label != "" {
		if err := json.Unmarshal([]byte(label), &entries); err != nil {
			// A single entry is stored as an object rather than an array.
			var entry metadata
			if err := json.Unmarshal([]byte(label), &entry); err != nil {
				return "", fmt.Errorf("parse devcontainer metadata: %w", err)
			}
			entries = []metadata{entry}
		}
	}
	remote, containerUser := "", imageUser
	for _, e := range entries {
		if e.RemoteUser != "" {
			remote = e.RemoteUser
		}
		if e.ContainerUser != "" {
			containerUser = e.ContainerUser
		}
	}
	switch {
	case remote != "":
		return remote, nil
	case containerUser != "":
		return containerUser, nil
	default:
		return "root", nil
	}
}

// lookupUser fills in the remote user's home directory, uid and gid.
func (c *Container) lookupUser() error {
	out, err := c.Output(c.User, "sh", "-c", `printf '%s\n' "$HOME"; id -u; id -g`)
	if err != nil {
		return fmt.Errorf("look up home of %s in container: %w", c.User, err)
	}
	fields := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(fields) != 3 || !strings.HasPrefix(fields[0], "/") {
		return fmt.Errorf("unexpected user details from container: %q", out)
	}
	c.Home = fields[0]
	if c.UID, err = strconv.Atoi(fields[1]); err != nil {
		return fmt.Errorf("parse uid %q: %w", fields[1], err)
	}
	if c.GID, err = strconv.Atoi(fields[2]); err != nil {
		return fmt.Errorf("parse gid %q: %w", fields[2], err)
	}
	return nil
}

// HasMount reports whether target is the destination of a mount of any type.
func (c *Container) HasMount(target string) bool {
	target = path.Clean(target)
	for _, m := range c.mounts {
		if path.Clean(m) == target {
			return true
		}
	}
	return false
}

// Covered reports whether target is a bind mount destination of the
// container or lies under one, so that writing it would write through to the
// host.
func (c *Container) Covered(target string) bool {
	return covered(c.binds, target)
}

// Overlaps reports whether target is covered by a bind mount or has one
// beneath it, so that copying a tree to target would write through to the
// host.
func (c *Container) Overlaps(target string) bool {
	return overlaps(c.binds, target)
}

// OverlapsMount reports whether target is covered by a mount of any type or
// has one beneath it.
func (c *Container) OverlapsMount(target string) bool {
	return overlaps(c.mounts, target)
}

// covered reports whether target is one of the mount destinations or lies
// under one.
func covered(mounts []string, target string) bool {
	target = path.Clean(target)
	for _, m := range mounts {
		if target == path.Clean(m) || strings.HasPrefix(target, strings.TrimSuffix(m, "/")+"/") {
			return true
		}
	}
	return false
}

// overlaps reports whether target is covered by one of the mount
// destinations or has one beneath it.
func overlaps(mounts []string, target string) bool {
	target = path.Clean(target)
	if covered(mounts, target) {
		return true
	}
	for _, m := range mounts {
		if strings.HasPrefix(m, strings.TrimSuffix(target, "/")+"/") {
			return true
		}
	}
	return false
}

// Output runs a command in the container as user and returns its output.
func (c *Container) Output(user string, args ...string) ([]byte, error) {
	return exec.Command("docker", append([]string{"exec", "--user", user, c.ID}, args...)...).Output()
}

// Run runs a command in the container as user and returns its combined
// output.
func (c *Container) Run(user string, args ...string) ([]byte, error) {
	return exec.Command("docker", append([]string{"exec", "--user", user, c.ID}, args...)...).CombinedOutput()
}

// OutputLimit runs a command in the container as user and returns its
// output. It stops the command and fails when the output is longer than
// limit bytes.
func (c *Container) OutputLimit(limit int64, user string, args ...string) ([]byte, error) {
	cmd := exec.Command("docker", append([]string{"exec", "--user", user, c.ID}, args...)...)
	stderr := &headBuffer{max: maxStderr}
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	out, readErr := io.ReadAll(io.LimitReader(stdout, limit+1))
	if int64(len(out)) > limit {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("output longer than %d bytes", limit)
	}
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("%w: %s", err, bytes.TrimSpace(stderr.buf.Bytes()))
	}
	return out, readErr
}

// maxStderr is the number of bytes of a command's error output OutputLimit
// keeps.
const maxStderr = 4096

// headBuffer keeps the first max bytes written to it and discards the rest.
type headBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *headBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.buf.Len(); room > 0 {
		b.buf.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// HasCommand reports whether name is on the remote user's login PATH.
func (c *Container) HasCommand(name string) bool {
	_, err := c.Output(c.User, "sh", "-lc", `command -v "$1"`, "sh", name)
	return err == nil
}

// Arch returns the container's architecture as Go names it.
func (c *Container) Arch() (string, error) {
	out, err := c.Output("root", "uname", "-m")
	if err != nil {
		return "", fmt.Errorf("uname in container: %w", err)
	}
	switch machine := strings.TrimSpace(string(out)); machine {
	case "x86_64":
		return "amd64", nil
	case "aarch64", "arm64":
		return "arm64", nil
	default:
		return "", fmt.Errorf("unsupported container architecture %s", machine)
	}
}

// ExtractHome unpacks a tar archive into the remote user's home directory,
// as that user so the files are owned by it.
func (c *Container) ExtractHome(archive []byte) error {
	return c.extract(c.User, c.Home, archive)
}

// ExtractRoot unpacks a tar archive at the root directory as root, keeping
// the owners recorded in the archive.
func (c *Container) ExtractRoot(archive []byte) error {
	return c.extract("root", "/", archive)
}

// ExtractRootFrom unpacks a tar archive read from r at the root directory as
// root, keeping the owners recorded in the archive. Unlike ExtractRoot it
// does not check the entries: the caller ensures none is inside a bind
// mount.
func (c *Container) ExtractRootFrom(r io.Reader) error {
	cmd := exec.Command("docker", "exec", "--interactive", "--user", "root", c.ID,
		"tar", "-x", "-f", "-", "-C", "/")
	cmd.Stdin = r
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("extract files to / in container: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

// extract unpacks archive at dir as user. It refuses archives with an entry
// inside one of the container's bind mounts: files are never copied into a
// bind mount, as it writes through to the host. Volumes and tmpfs mounts
// stay in Docker, so files are copied into them.
func (c *Container) extract(user, dir string, archive []byte) error {
	names, err := entryNames(archive)
	if err != nil {
		return err
	}
	for _, name := range names {
		if target := path.Join(dir, name); c.Covered(target) {
			return fmt.Errorf("not copying %s into the container: it is inside a bind mount", target)
		}
	}
	cmd := exec.Command("docker", "exec", "--interactive", "--user", user, c.ID,
		"tar", "-x", "-f", "-", "-C", dir)
	cmd.Stdin = bytes.NewReader(archive)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("extract files to %s in container: %w: %s", dir, err, bytes.TrimSpace(out))
	}
	return nil
}

// entryNames returns the names of the entries of a tar archive.
func entryNames(archive []byte) ([]string, error) {
	var names []string
	tr := tar.NewReader(bytes.NewReader(archive))
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read archive: %w", err)
		}
		names = append(names, h.Name)
	}
}
