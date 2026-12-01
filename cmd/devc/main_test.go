package main

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/antevens/devc/internal/container"
)

func TestCompletion(t *testing.T) {
	var buf bytes.Buffer
	if err := completion(&buf, []string{"zsh"}); err == nil {
		t.Error("zsh: want an error")
	}
	if err := completion(&buf, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not installed")
	}
	words := append(append([]string{}, commands...), "--no-history", "--no-sysbox", "--help", "--version")
	tests := []struct {
		cur  string
		want []string
	}{
		{"", words},
		{"--no", []string{"--no-history", "--no-sysbox"}},
	}
	for _, tt := range tests {
		script := buf.String() + "COMP_WORDS=(devc '" + tt.cur + "')\nCOMP_CWORD=1\n_devc_complete\nprintf '%s\\n' \"${COMPREPLY[@]}\"\n"
		out, err := exec.Command("bash", "-c", script).Output()
		if err != nil {
			t.Fatal(err)
		}
		if want := strings.Join(tt.want, "\n") + "\n"; string(out) != want {
			t.Errorf("completions of %q: got %q, want %q", tt.cur, out, want)
		}
	}
}

func TestReport(t *testing.T) {
	if got := report(nil); got != 0 {
		t.Errorf("nil: %d", got)
	}
	err := exec.Command("sh", "-c", "exit 3").Run()
	if got := report(err); got != 3 {
		t.Errorf("exit 3: %d", got)
	}
}

func TestRunHelp(t *testing.T) {
	for _, args := range [][]string{nil, {"--help"}, {"--version"}} {
		if got := run(context.Background(), args); got != 0 {
			t.Errorf("run(%v) = %d", args, got)
		}
	}
}

func TestConfirm(t *testing.T) {
	targets := []container.Summary{{ID: "0123456789abcdef", Name: "repo-app-1"}}
	for answer, want := range map[string]bool{"y\n": true, "YES\n": true, "n\n": false, "\n": false, "": false, "yep\n": false} {
		var out bytes.Buffer
		got, err := confirm(strings.NewReader(answer), &out, targets, "/src/repo")
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("answer %q: got %v, want %v", answer, got, want)
		}
		if !strings.Contains(out.String(), "repo-app-1 (0123456789ab) for /src/repo") {
			t.Errorf("prompt lacks the devcontainer:\n%s", out.String())
		}
	}
}
