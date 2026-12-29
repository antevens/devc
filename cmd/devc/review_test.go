package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/antevens/devc/internal/forge"
)

func TestPrintChanges(t *testing.T) {
	changes := []forge.Change{
		{Forge: forge.Forge{Kind: forge.GitHub}, Role: forge.Author, Number: 12, Author: "alice", Source: "feature", Title: "Add the thing"},
		{Forge: forge.Forge{Kind: forge.GitLab}, Role: forge.Reviewer, Number: 7, Author: "bob", Source: "fix", Title: "Fix\x1b]52;c;eA==\x07 it\u202e\tnow", Draft: true},
	}
	var out bytes.Buffer
	if err := printChanges(&out, changes); err != nil {
		t.Fatal(err)
	}
	want := "ID   ROLE      AUTHOR  BRANCH   TITLE\n" +
		"#12  author    alice   feature  Add the thing\n" +
		"!7   reviewer  bob     fix      [draft] Fix\ufffd]52;c;eA==\ufffd it\ufffd\ufffdnow\n"
	if out.String() != want {
		t.Errorf("got\n%s\nwant\n%s", out.String(), want)
	}
}

func TestReviewArguments(t *testing.T) {
	for args, want := range map[string]string{
		"#1 #2": "too many arguments",
		"-h":    "unknown option -h",
	} {
		err := review(context.Background(), nil, strings.Fields(args), &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want an error containing %q", args, err, want)
		}
	}
}
