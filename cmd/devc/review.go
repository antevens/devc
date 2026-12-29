package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/antevens/devc/internal/forge"
	"github.com/antevens/devc/internal/project"
)

// review lists the open pull and merge requests of the workspace's
// repositories that request the user's review or that the user authored
// or, with a reference in args, runs a claude session reviewing that one,
// or working on it when the user authored it.
func review(ctx context.Context, p *project.Project, args []string, out io.Writer) error {
	switch {
	case len(args) > 1:
		return errors.New("review: too many arguments, want at most one pull or merge request")
	case len(args) == 1 && strings.HasPrefix(args[0], "-"):
		return fmt.Errorf("review: unknown option %s", args[0])
	case len(args) == 1:
		change, err := p.Change(ctx, args[0])
		if err != nil {
			return err
		}
		return p.Review(ctx, change)
	}
	changes, err := p.Changes(ctx)
	if len(changes) == 0 {
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, "No open pull or merge request is yours or requests your review")
		return err
	}
	return errors.Join(printChanges(out, changes), err)
}

// printChanges writes the changes to out as a table. Their text, written by
// others, is printed without control characters.
func printChanges(out io.Writer, changes []forge.Change) error {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tROLE\tAUTHOR\tBRANCH\tTITLE")
	for _, c := range changes {
		title := printable(c.Title)
		if c.Draft {
			title = "[draft] " + title
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", c.Ref(), c.Role, printable(c.Author), printable(c.Source), title)
	}
	return w.Flush()
}

// printable returns s with control and bidirectional formatting characters
// replaced by U+FFFD, so that text from others cannot drive the terminal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return unicode.ReplacementChar
		}
		return r
	}, s)
}
