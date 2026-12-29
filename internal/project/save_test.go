package project

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antevens/devc/internal/share"
)

// reviewHome returns a home directory with the files of names in ~/.ai,
// each holding "host\n", and the changes to them: names, then removed, the
// files the container deleted, and added, files only in the container.
func reviewHome(t *testing.T, names, removed, added []string) (string, []share.Change) {
	t.Helper()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".ai"), 0o755); err != nil {
		t.Fatal(err)
	}
	var changes []share.Change
	for _, name := range append(append([]string{}, names...), removed...) {
		if err := os.WriteFile(filepath.Join(home, ".ai", name), []byte("host\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range names {
		changes = append(changes, share.Change{Name: ".ai/" + name, Host: []byte("host\n"), Container: []byte("container\n"), InHost: true, InContainer: true})
	}
	for _, name := range removed {
		changes = append(changes, share.Change{Name: ".ai/" + name, Host: []byte("host\n"), InHost: true})
	}
	for _, name := range added {
		changes = append(changes, share.Change{Name: ".ai/" + name, Container: []byte("container\n"), InContainer: true, Mode: 0o644})
	}
	return home, changes
}

// readAI returns the contents of ~/.ai/name in home, or "missing".
func readAI(t *testing.T, home, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, ".ai", name))
	if os.IsNotExist(err) {
		return "missing"
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestReview(t *testing.T) {
	if _, err := exec.LookPath("diff"); err != nil {
		t.Skip("diff not installed")
	}
	home, changes := reviewHome(t, []string{"a", "b"}, []string{"c"}, nil)
	var out bytes.Buffer
	if err := review(changes, home, strings.NewReader("y\n\nyes\n"), &out, false); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"a": "container\n", "b": "host\n", "c": "missing"} {
		if got := readAI(t, home, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	for _, want := range []string{reviewHelp + ".\n", "-host\n+container\n",
		"Save ~/.ai/a on the host? [y/N/a/d] Saved ~/.ai/a\n",
		"Save ~/.ai/b on the host? [y/N/a/d] \n",
		"Remove ~/.ai/c from the host? [y/N/a/d] Removed ~/.ai/c\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if err := review(changes[1:2], home, strings.NewReader(""), &out, false); err != nil {
		t.Fatal(err)
	}
	if got := readAI(t, home, "b"); got != "host\n" {
		t.Errorf("b after end of input = %q, want the host's", got)
	}
}

func TestReviewAll(t *testing.T) {
	if _, err := exec.LookPath("diff"); err != nil {
		t.Skip("diff not installed")
	}
	home, changes := reviewHome(t, []string{"a", "b"}, []string{"c"}, []string{"d"})
	var out bytes.Buffer
	if err := review(changes, home, strings.NewReader("n\na\n"), &out, false); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"a": "host\n", "b": "container\n", "c": "missing", "d": "container\n"} {
		if got := readAI(t, home, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	got := out.String()
	if want := "Save ~/.ai/b on the host? [y/N/a/d] Saved ~/.ai/b\nRemoved ~/.ai/c\nSaved ~/.ai/d\n"; !strings.HasSuffix(got, want) {
		t.Errorf("output does not end in %q:\n%s", want, got)
	}
	if n := strings.Count(got, "[y/N/a/d]"); n != 2 {
		t.Errorf("asked %d questions, want 2:\n%s", n, got)
	}
}

func TestReviewNone(t *testing.T) {
	if _, err := exec.LookPath("diff"); err != nil {
		t.Skip("diff not installed")
	}
	home, changes := reviewHome(t, []string{"a", "b"}, []string{"c"}, []string{"d"})
	var out bytes.Buffer
	if err := review(changes, home, strings.NewReader("y\nd\n"), &out, false); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"a": "container\n", "b": "host\n", "c": "host\n", "d": "missing"} {
		if got := readAI(t, home, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	got := out.String()
	if want := "Save ~/.ai/b on the host? [y/N/a/d] "; !strings.HasSuffix(got, want) {
		t.Errorf("output does not end in %q:\n%s", want, got)
	}
}

func TestParseAnswer(t *testing.T) {
	tests := map[string]answer{
		"y\n": yes, "YES\n": yes, " y \n": yes,
		"a\n": all, "All\n": all,
		"d\n": none, "none\n": none,
		"\n": no, "n\n": no, "no\n": no, "q\n": no, "ya\n": no,
	}
	for line, want := range tests {
		if got := parseAnswer(line); got != want {
			t.Errorf("parseAnswer(%q) = %v, want %v", line, got, want)
		}
	}
}

func TestReviewEscapesNames(t *testing.T) {
	if _, err := exec.LookPath("diff"); err != nil {
		t.Skip("diff not installed")
	}
	home := t.TempDir()
	changes := []share.Change{
		{Name: ".ai/x\x1b[1A\x1b[2K\nSave ~/.ai/y", Container: []byte("x\n"), InContainer: true},
	}
	var out bytes.Buffer
	if err := review(changes, home, strings.NewReader("n\n"), &out, false); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if strings.ContainsRune(got, 0x1b) {
		t.Errorf("output has an escape character:\n%q", got)
	}
	escaped := `~/.ai/x\x1b[1A\x1b[2K\x0aSave ~/.ai/y`
	for _, want := range []string{"  " + escaped + "\n", "Save " + escaped + " on the host? [y/N/a/d] "} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%q", want, got)
		}
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 0 {
		t.Errorf("home has %v, %v; want nothing saved", entries, err)
	}
}
