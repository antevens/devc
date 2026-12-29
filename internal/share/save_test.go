package share

import (
	"archive/tar"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/antevens/devc/internal/archive"
	"github.com/antevens/devc/internal/assets"
)

// tarOf returns a tar archive of headers, each with the contents in data
// for its name.
func tarOf(t *testing.T, headers []*tar.Header, data map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, h := range headers {
		body := data[h.Name]
		h.Size = int64(len(body))
		if h.Typeflag != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestReadFiles(t *testing.T) {
	entries := []string{".claude/settings.json", ".ai"}
	data := tarOf(t, []*tar.Header{
		{Name: ".ai/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: ".ai/AI.md", Typeflag: tar.TypeReg, Mode: 0o644},
		{Name: ".ai/empty", Typeflag: tar.TypeReg, Mode: 0o600},
		{Name: ".ai/link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		{Name: ".ai/fifo", Typeflag: tar.TypeFifo},
		{Name: ".claude/settings.json", Typeflag: tar.TypeReg, Mode: 0o755},
	}, map[string]string{".ai/AI.md": "rules", ".claude/settings.json": "{}"})
	files, err := readFiles(bytes.NewReader(data), entries)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for name, f := range files {
		got[name] = f.other + "|" + string(f.data) + "|" + f.mode.String()
	}
	want := map[string]string{
		".ai/AI.md":             "|rules|-rw-r--r--",
		".ai/empty":             "||-rw-------",
		".ai/link":              "a symlink||----------",
		".ai/fifo":              "not a regular file||----------",
		".claude/settings.json": "|{}|-rwxr-xr-x",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if files[".ai/empty"].data == nil {
		t.Error("empty file has nil data")
	}

	for _, name := range []string{"../.ai/x", "/.ai/x", ".claude/settings.json.bak", ".claude/projects/x", ".aix"} {
		data := tarOf(t, []*tar.Header{{Name: name, Typeflag: tar.TypeReg}}, nil)
		if _, err := readFiles(bytes.NewReader(data), entries); err == nil {
			t.Errorf("%s: got no error", name)
		}
	}
}

func TestReadFilesLarge(t *testing.T) {
	large := strings.Repeat("x", maxSavedFile+1)
	data := tarOf(t, []*tar.Header{{Name: ".ai/large", Typeflag: tar.TypeReg}}, map[string]string{".ai/large": large})
	files, err := readFiles(bytes.NewReader(data), []string{".ai"})
	if err != nil {
		t.Fatal(err)
	}
	if f := files[".ai/large"]; f.data != nil || f.sum == ([32]byte{}) {
		t.Errorf("large file: data %d bytes, sum %x; want no data and a sum", len(f.data), f.sum)
	}
}

func TestCompare(t *testing.T) {
	read := func(data map[string]string, headers ...*tar.Header) map[string]file {
		t.Helper()
		for name := range data {
			headers = append(headers, &tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644})
		}
		files, err := readFiles(bytes.NewReader(tarOf(t, headers, data)), []string{".ai"})
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	large := strings.Repeat("x", maxSavedFile+1)
	host := read(map[string]string{
		".ai/same": "same", ".ai/changed": "old", ".ai/deleted": "gone",
		".ai/large": large, ".ai/linked": "file",
	})
	container := read(map[string]string{
		".ai/same": "same", ".ai/changed": "new", ".ai/added": "added",
		".ai/large": large + "y",
	}, &tar.Header{Name: ".ai/linked", Typeflag: tar.TypeSymlink, Linkname: "x"})

	changes, notes := compare(host, container)
	var got []string
	for _, c := range changes {
		got = append(got, c.Name+":"+string(c.Host)+">"+string(c.Container))
	}
	want := []string{".ai/added:>added", ".ai/changed:old>new", ".ai/deleted:gone>"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("changes = %v, want %v", got, want)
	}
	if changes[0].InHost || !changes[0].InContainer || !changes[2].InHost || changes[2].InContainer {
		t.Errorf("existence wrong: %+v", changes)
	}
	wantNotes := []string{
		"~/.ai/large differs from the host and is larger than 1 MiB, not showing it",
		"~/.ai/linked is a symlink in the container, not comparing it",
	}
	if !reflect.DeepEqual(notes, wantNotes) {
		t.Errorf("notes = %q, want %q", notes, wantNotes)
	}
}

func TestDiff(t *testing.T) {
	if _, err := exec.LookPath("diff"); err != nil {
		t.Skip("diff not installed")
	}
	tests := []struct {
		name string
		ch   Change
		want string
	}{
		{"changed", Change{Name: ".ai/AI.md", Host: []byte("a\nb\n"), Container: []byte("a\nc\x1b]52;c;x\x07\u202e\n"), InHost: true, InContainer: true},
			"--- host ~/.ai/AI.md\n+++ container ~/.ai/AI.md\n@@ -1,2 +1,2 @@\n a\n-b\n+c\\x1b]52;c;x\\x07\\u202e\n"},
		{"added", Change{Name: ".ai/new", Container: []byte("x\n"), InContainer: true},
			"--- host ~/.ai/new\n+++ container ~/.ai/new\n@@ -0,0 +1 @@\n+x\n"},
		{"deleted", Change{Name: ".ai/old", Host: []byte("x\n"), InHost: true},
			"--- host ~/.ai/old\n+++ container ~/.ai/old\n@@ -1 +0,0 @@\n-x\n"},
		{"binary", Change{Name: ".ai/bin", Host: []byte("a"), Container: []byte("\x00"), InHost: true, InContainer: true},
			"Binary file ~/.ai/bin differs\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.ch.Diff()
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}
}

func TestDiffEscapesName(t *testing.T) {
	if _, err := exec.LookPath("diff"); err != nil {
		t.Skip("diff not installed")
	}
	name := ".ai/x\x1b[2K\n+fake\u202e"
	escaped := `~/.ai/x\x1b[2K\x0a+fake\u202e`
	text := Change{Name: name, Container: []byte("x\n"), InContainer: true}
	got, err := text.Diff()
	if err != nil {
		t.Fatal(err)
	}
	if want := "--- host " + escaped + "\n+++ container " + escaped + "\n@@ -0,0 +1 @@\n+x\n"; got != want {
		t.Errorf("text diff:\n got %q\nwant %q", got, want)
	}
	bin := Change{Name: name, Container: []byte("\x00"), InContainer: true}
	if got, err := bin.Diff(); err != nil || got != "Binary file "+escaped+" differs\n" {
		t.Errorf("binary diff: got %q, %v", got, err)
	}
}

func TestCompareEscapesNames(t *testing.T) {
	_, notes := compare(nil, map[string]file{".ai/\x1b]0;x\x07": {other: "a symlink"}})
	want := []string{`~/.ai/\x1b]0;x\x07 is a symlink in the container, not comparing it`}
	if !reflect.DeepEqual(notes, want) {
		t.Errorf("notes = %q, want %q", notes, want)
	}
}

func TestEscape(t *testing.T) {
	tests := []struct {
		in, name, text string
	}{
		{"plain ~/.ai/AI.md", "plain ~/.ai/AI.md", "plain ~/.ai/AI.md"},
		{"a\tb\nc", `a\x09b\x0ac`, "a\tb\nc"},
		{"\x1b[31m\x07\x7f", `\x1b[31m\x07\x7f`, `\x1b[31m\x07\x7f`},
		{"\u009b2J", `\u009b2J`, `\u009b2J`},
		{"left\u202eright\u200b", `left\u202eright\u200b`, `left\u202eright\u200b`},
		{"tag\U000e0041", `tag\U000e0041`, `tag\U000e0041`},
		{"héllo ✓", "héllo ✓", "héllo ✓"},
	}
	for _, tt := range tests {
		if got := Escape(tt.in); got != tt.name {
			t.Errorf("Escape(%q) = %q, want %q", tt.in, got, tt.name)
		}
		if got := escapeControls(tt.in); got != tt.text {
			t.Errorf("escapeControls(%q) = %q, want %q", tt.in, got, tt.text)
		}
	}
}

func TestColorDiff(t *testing.T) {
	in := "--- host ~/x\n+++ container ~/x\n@@ -1 +1 @@\n--- removed\n+added\n context\n"
	want := "\x1b[1m--- host ~/x\x1b[0m\n\x1b[1m+++ container ~/x\x1b[0m\n\x1b[36m@@ -1 +1 @@\x1b[0m\n" +
		"\x1b[31m--- removed\x1b[0m\n\x1b[32m+added\x1b[0m\n context\n"
	if got := ColorDiff(in); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestSave(t *testing.T) {
	home := t.TempDir()
	dotfiles := t.TempDir()
	write := func(p, data string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, ".ai/AI.md"), "old", 0o600)
	write(filepath.Join(dotfiles, "settings.json"), "{}", 0o640)
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, ".claude/settings.json")
	if err := os.Symlink(filepath.Join(dotfiles, "settings.json"), link); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(home, ".ai/old"), "x", 0o644)

	changes := []Change{
		{Name: ".ai/AI.md", Container: []byte("new"), InHost: true, InContainer: true, Mode: 0o777},
		{Name: ".claude/settings.json", Container: []byte(`{"a":1}`), InHost: true, InContainer: true, Mode: 0o600},
		{Name: ".ai/skills/x/run.sh", Container: []byte("run"), InContainer: true, Mode: 0o777},
		{Name: ".ai/old", InHost: true},
	}
	for _, ch := range changes {
		if err := ch.Save(home); err != nil {
			t.Fatalf("%s: %v", ch.Name, err)
		}
	}
	check := func(p, data string, mode os.FileMode) {
		t.Helper()
		got, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != data || info.Mode().Perm() != mode {
			t.Errorf("%s: got %q %v, want %q %v", p, got, info.Mode().Perm(), data, mode)
		}
	}
	check(filepath.Join(home, ".ai/AI.md"), "new", 0o600)
	check(filepath.Join(dotfiles, "settings.json"), `{"a":1}`, 0o640)
	check(filepath.Join(home, ".ai/skills/x/run.sh"), "run", 0o755)
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("symlink replaced: %v, %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".ai/old")); !os.IsNotExist(err) {
		t.Errorf("removed file exists: %v", err)
	}
	leftovers, _ := filepath.Glob(filepath.Join(dotfiles, ".*.devc-*"))
	if len(leftovers) > 0 {
		t.Errorf("temporary files left: %v", leftovers)
	}
}

func TestChangedSince(t *testing.T) {
	src := t.TempDir()
	for _, name := range []string{"a", "b"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	copied := Copied{}
	a := archive.New(0, 0)
	if err := a.AddTreeFunc(".ai", src, nil, changedSince(Copied{}, copied)); err != nil {
		t.Fatal(err)
	}
	if len(copied) != 2 {
		t.Fatalf("recorded %v, want 2 files", copied)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(src, "b"), later, later); err != nil {
		t.Fatal(err)
	}
	changed := Copied{}
	var added []string
	include := changedSince(copied, changed)
	a = archive.New(0, 0)
	err := a.AddTreeFunc(".ai", src, nil, func(name string, info os.FileInfo) bool {
		ok := include(name, info)
		if ok {
			added = append(added, name)
		}
		return ok
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".ai/b"}; !reflect.DeepEqual(added, want) {
		t.Errorf("added %v, want %v", added, want)
	}
	if _, ok := changed[".ai/b"]; !ok || len(changed) != 1 {
		t.Errorf("changed = %v, want .ai/b", changed)
	}
}

// TestArchiveHomeScript runs the container's archive script on the host.
func TestArchiveHomeScript(t *testing.T) {
	for _, cmd := range []string{"bash", "tar"} {
		if _, err := exec.LookPath(cmd); err != nil {
			t.Skipf("%s not installed", cmd)
		}
	}
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".ai/sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".ai/sub/AI.md"), []byte("rules"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(home, ".ai/link")); err != nil {
		t.Fatal(err)
	}
	entries := []string{".claude/settings.json", ".ai"}
	out, err := exec.Command("bash", append([]string{"-c", string(assets.ArchiveHome), "archive-home", home}, entries...)...).Output()
	if err != nil {
		t.Fatal(err)
	}
	files, err := readFiles(bytes.NewReader(out), entries)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(files[".ai/sub/AI.md"].data); got != "rules" {
		t.Errorf(".ai/sub/AI.md = %q, want rules", got)
	}
	if got := files[".ai/link"].other; got != "a symlink" {
		t.Errorf(".ai/link is %q, want a symlink", got)
	}
	if len(files) != 2 {
		t.Errorf("files = %v, want 2", files)
	}

	out, err = exec.Command("bash", "-c", string(assets.ArchiveHome), "archive-home", home, ".claude").Output()
	if err != nil || len(out) != 0 {
		t.Errorf("no entries: got %d bytes, %v; want none", len(out), err)
	}
}

// TestArchiveHomeScriptExcludes runs the container's archive script with
// excluded paths on the host.
func TestArchiveHomeScriptExcludes(t *testing.T) {
	for _, cmd := range []string{"bash", "tar"} {
		if _, err := exec.LookPath(cmd); err != nil {
			t.Skipf("%s not installed", cmd)
		}
	}
	home := t.TempDir()
	for name, data := range map[string]string{
		".claude/skills/mine/SKILL.md":      "mine",
		".claude/skills/.hidden/SKILL.md":   "hidden",
		".claude/skills/synced/s/SKILL.md":  "synced",
		".claude/skills/.trash/1/SKILL.md":  "trash",
		".claude/agents/synced/a.md":        "agent",
		".claude/elsewhere/synced/SKILL.md": "linked",
	} {
		p := filepath.Join(home, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A symlink holding an excluded path is archived as the symlink.
	if err := os.Symlink(filepath.Join(home, ".claude/elsewhere"), filepath.Join(home, ".claude/linked")); err != nil {
		t.Fatal(err)
	}
	entries := []string{".claude/skills", ".claude/agents", ".claude/linked", ".claude/excluded"}
	args := []string{
		"-c", string(assets.ArchiveHome), "archive-home",
		"-x", ".claude/skills/synced", "-x", ".claude/skills/.trash",
		"-x", ".claude/linked/synced", "-x", ".claude/excluded", home,
	}
	out, err := exec.Command("bash", append(args, entries...)...).Output()
	if err != nil {
		t.Fatal(err)
	}
	files, err := readFiles(bytes.NewReader(out), entries)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for name, f := range files {
		got[name] = string(f.data) + f.other
	}
	want := map[string]string{
		".claude/skills/mine/SKILL.md":    "mine",
		".claude/skills/.hidden/SKILL.md": "hidden",
		".claude/agents/synced/a.md":      "agent",
		".claude/linked":                  "a symlink",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
}

func TestSkippedIn(t *testing.T) {
	tests := []struct {
		entry string
		want  []string
	}{
		{".claude/skills", []string{".staging", ".trash", "synced"}},
		{".claude/plugins", []string{".trash", "synced"}},
		{".claude/agents", nil},
		{".claude/skills/synced", nil},
		{".ai", nil},
	}
	for _, tt := range tests {
		if got := skippedIn(tt.entry); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("skippedIn(%q) = %q, want %q", tt.entry, got, tt.want)
		}
	}
}
