package share

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/antevens/devc/internal/archive"
	"github.com/antevens/devc/internal/assets"
	"github.com/antevens/devc/internal/container"
)

// Saved are the entries of the shared trees, relative to the home
// directory, whose changes in the container Changes finds: the user's
// Claude and AI configuration, not Claude's state.
var Saved = []string{
	".claude/settings.json",
	".claude/CLAUDE.md",
	".claude/keybindings.json",
	".claude/agents",
	".claude/commands",
	".claude/hooks",
	".claude/output-styles",
	".claude/skills",
	".ai",
}

const (
	// maxSavedFile is the size of the largest file Changes shows.
	maxSavedFile = 1 << 20
	// maxSavedArchive is the size of the largest archive of the Saved
	// entries read from the container.
	maxSavedArchive = 64 << 20
)

// Change is a file of the Saved entries that differs between the host and
// the container.
type Change struct {
	// Name is the file's path relative to the home directory, slash
	// separated.
	Name string
	// Host and Container are the file's contents, when InHost and
	// InContainer report that it exists there.
	Host, Container     []byte
	InHost, InContainer bool
	// Mode is the file's permissions in the container.
	Mode fs.FileMode
}

// file is a regular file read from an archive.
type file struct {
	// data is nil for files larger than maxSavedFile.
	data []byte
	sum  [sha256.Size]byte
	mode fs.FileMode
	// other describes an entry that is not a regular file, empty for one
	// that is.
	other string
}

// Changes returns the files of the Saved entries that differ between the
// host and the container, sorted by name, and notes on the files that
// differ but are not compared: files larger than 1 MiB and entries that are
// not regular files in the container. Entries the container bind mounts are
// the host's and are left out, as are the entries the Trees skip.
func Changes(c *container.Container, home string) ([]Change, []string, error) {
	var entries []string
	for _, e := range Saved {
		if !c.Overlaps(path.Join(c.Home, e)) {
			entries = append(entries, e)
		}
	}
	if len(entries) == 0 {
		return nil, nil, nil
	}
	args := []string{"bash", "-c", string(assets.ArchiveHome), "archive-home"}
	for _, e := range entries {
		for _, rel := range skippedIn(e) {
			args = append(args, "-x", path.Join(e, rel))
		}
	}
	args = append(args, c.Home)
	out, err := c.OutputLimit(maxSavedArchive, c.User, append(args, entries...)...)
	if err != nil {
		return nil, nil, fmt.Errorf("archive files in the container: %w", err)
	}
	inContainer, err := readFiles(bytes.NewReader(out), entries)
	if err != nil {
		return nil, nil, fmt.Errorf("read archive from the container: %w", err)
	}

	a := archive.New(0, 0)
	for _, e := range entries {
		skip := map[string]bool{}
		for _, rel := range skippedIn(e) {
			skip[rel] = true
		}
		if err := a.AddTree(e, filepath.Join(home, filepath.FromSlash(e)), skip); err != nil {
			return nil, nil, err
		}
	}
	data, err := a.Bytes()
	if err != nil {
		return nil, nil, err
	}
	inHost, err := readFiles(bytes.NewReader(data), entries)
	if err != nil {
		return nil, nil, err
	}
	changes, notes := compare(inHost, inContainer)
	return changes, notes, nil
}

// skippedIn returns the entries the Trees skip inside entry, a slash
// separated path relative to the home directory, sorted and relative to
// entry.
func skippedIn(entry string) []string {
	var paths []string
	for _, t := range Trees {
		for s := range t.Skip {
			if rel, ok := strings.CutPrefix(path.Join(t.Name, s), entry+"/"); ok {
				paths = append(paths, rel)
			}
		}
	}
	slices.Sort(paths)
	return paths
}

// compare returns the files that differ between host and container, sorted
// by name, and notes on those it cannot show.
func compare(host, container map[string]file) ([]Change, []string) {
	names := map[string]bool{}
	for name := range host {
		names[name] = true
	}
	for name := range container {
		names[name] = true
	}
	var changes []Change
	var notes []string
	for _, name := range slices.Sorted(maps.Keys(names)) {
		h, inHost := host[name]
		c, inContainer := container[name]
		switch {
		case inContainer && c.other != "":
			notes = append(notes, fmt.Sprintf("%s is %s in the container, not comparing it", displayName(name), c.other))
		case inHost && inContainer && h.sum == c.sum:
		case inHost && h.data == nil, inContainer && c.data == nil:
			notes = append(notes, fmt.Sprintf("%s differs from the host and is larger than 1 MiB, not showing it", displayName(name)))
		default:
			changes = append(changes, Change{
				Name: name, Host: h.data, Container: c.data,
				InHost: inHost, InContainer: inContainer, Mode: c.mode,
			})
		}
	}
	return changes, notes
}

// readFiles returns the files of a tar archive by name, keeping the
// contents of those no larger than maxSavedFile. Directories are left out.
// It fails on an entry outside entries.
func readFiles(r io.Reader, entries []string) (map[string]file, error) {
	files := map[string]file{}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, err
		}
		name := strings.TrimSuffix(strings.TrimPrefix(h.Name, "./"), "/")
		if !fs.ValidPath(name) || !inEntries(name, entries) {
			return nil, fmt.Errorf("unexpected archive entry %q", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			continue
		case tar.TypeReg:
		case tar.TypeSymlink:
			files[name] = file{other: "a symlink"}
			continue
		default:
			files[name] = file{other: "not a regular file"}
			continue
		}
		hash := sha256.New()
		var data []byte
		if h.Size <= maxSavedFile {
			if data, err = io.ReadAll(io.TeeReader(tr, hash)); err != nil {
				return nil, err
			}
		} else if _, err := io.Copy(hash, tr); err != nil {
			return nil, err
		}
		f := file{data: data, mode: fs.FileMode(h.Mode).Perm()}
		hash.Sum(f.sum[:0])
		files[name] = f
	}
}

// inEntries reports whether name is one of entries or inside one.
func inEntries(name string, entries []string) bool {
	for _, e := range entries {
		if name == e || strings.HasPrefix(name, e+"/") {
			return true
		}
	}
	return false
}

// DisplayName returns the file's name for the terminal: ~/ and its path
// with control and format characters escaped.
func (ch Change) DisplayName() string {
	return displayName(ch.Name)
}

// displayName returns ~/ and name with control and format characters
// escaped.
func displayName(name string) string {
	return "~/" + Escape(name)
}

// Diff returns a unified diff of the change from the host's file to the
// container's, made by diff(1), with control characters other than tab and
// newline escaped. A binary file is described in one line.
func (ch Change) Diff() (string, error) {
	if binary(ch.Host) || binary(ch.Container) {
		return fmt.Sprintf("Binary file %s differs\n", ch.DisplayName()), nil
	}
	dir, err := os.MkdirTemp("", "devc-diff-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	hostFile, err := diffFile(dir, "host", ch.Host, ch.InHost)
	if err != nil {
		return "", err
	}
	containerFile, err := diffFile(dir, "container", ch.Container, ch.InContainer)
	if err != nil {
		return "", err
	}
	label := ch.DisplayName()
	out, err := exec.Command("diff", "-u", "--label", "host "+label, "--label", "container "+label, hostFile, containerFile).Output()
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit) && exit.ExitCode() == 1:
	case errors.As(err, &exit):
		return "", fmt.Errorf("diff: %w: %s", err, bytes.TrimSpace(exit.Stderr))
	case errors.Is(err, exec.ErrNotFound):
		return "", errors.New("diff not found in PATH")
	default:
		return "", fmt.Errorf("diff: %w", err)
	}
	return escapeControls(string(out)), nil
}

// diffFile writes data to name in dir and returns its path, or returns
// /dev/null when the file does not exist.
func diffFile(dir, name string, data []byte, exists bool) (string, error) {
	if !exists {
		return os.DevNull, nil
	}
	p := filepath.Join(dir, name)
	return p, os.WriteFile(p, data, 0o600)
}

// binary reports whether data is not UTF-8 text.
func binary(data []byte) bool {
	return bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data)
}

// Escape returns s with control characters, and format characters such as
// bidirectional overrides, written as Go escapes, so they can neither act on
// the terminal nor disguise the text.
func Escape(s string) string {
	return escape(s, false)
}

// escapeControls is Escape keeping tabs and newlines.
func escapeControls(s string) string {
	return escape(s, true)
}

// escape writes the control and format characters of s as Go escapes,
// keeping tabs and newlines when layout is set.
func escape(s string, layout bool) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case layout && (r == '\t' || r == '\n'), !unicode.IsControl(r) && !unicode.Is(unicode.Cf, r):
			b.WriteRune(r)
		case r < 0x80:
			fmt.Fprintf(&b, `\x%02x`, r)
		case r <= 0xffff:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			fmt.Fprintf(&b, `\U%08x`, r)
		}
	}
	return b.String()
}

// ColorDiff colors a unified diff for a terminal: file headers bold, removed
// lines red, added lines green and hunk headers cyan.
func ColorDiff(diff string) string {
	var b strings.Builder
	header := true
	for line := range strings.Lines(diff) {
		text := strings.TrimSuffix(line, "\n")
		color := ""
		switch {
		case strings.HasPrefix(text, "@@"):
			header = false
			color = "36"
		case header:
			color = "1"
		case strings.HasPrefix(text, "-"):
			color = "31"
		case strings.HasPrefix(text, "+"):
			color = "32"
		}
		if color == "" {
			b.WriteString(line)
			continue
		}
		fmt.Fprintf(&b, "\x1b[%sm%s\x1b[0m%s", color, text, line[len(text):])
	}
	return b.String()
}

// Save writes the container's version of the file to the host, or removes
// the host's file when the container has none. An existing file is replaced
// at the end of its symlinks and keeps its permissions. A new file gets the
// container's permissions without write access for group and others.
func (ch Change) Save(home string) error {
	p := filepath.Join(home, filepath.FromSlash(ch.Name))
	if !ch.InContainer {
		return os.Remove(p)
	}
	target, mode := p, ch.Mode&0o755
	info, err := os.Stat(p)
	switch {
	case err == nil:
		if target, err = filepath.EvalSymlinks(p); err != nil {
			return err
		}
		mode = info.Mode().Perm()
	case errors.Is(err, fs.ErrNotExist):
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
	default:
		return err
	}
	return writeFile(target, ch.Container, mode)
}

// writeFile replaces the file at p with data and mode, through a temporary
// file renamed over it.
func writeFile(p string, data []byte, mode fs.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(p), "."+filepath.Base(p)+".devc-*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(mode)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), p)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}
