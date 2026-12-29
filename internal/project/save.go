package project

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/antevens/devc/internal/container"
	"github.com/antevens/devc/internal/share"
)

// offerSave shows each file of share.Saved that differs between the
// container and the host as a diff, and asks whether to save the
// container's version on the host. It does nothing unless stdin and stdout
// are terminals.
func (p *Project) offerSave(c *container.Container) error {
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return nil
	}
	changes, notes, err := share.Changes(c, p.home)
	if err != nil {
		return fmt.Errorf("not offering to save changes made in the container: %w", err)
	}
	for _, note := range notes {
		warn(errors.New(note))
	}
	return review(changes, p.home, os.Stdin, os.Stdout, true)
}

// answer is a reply to a review question.
type answer int

const (
	// no skips the change.
	no answer = iota
	// yes applies the change.
	yes
	// all applies the change and every change after it.
	all
	// none skips the change and every change after it.
	none
)

// reviewHelp explains the answers to the review questions.
const reviewHelp = "y applies a change on the host, n skips it, a applies it and every change after it, d skips it and every change after it"

// review lists the changes, then writes each to out as a diff, colored with
// color, asks whether to apply it on the host, reading the answers from in,
// and saves the confirmed ones in home. After an answer of all the remaining
// changes are applied without diffs or questions; after none, or the end of
// in, the review stops. A file that cannot be saved is reported and the
// review goes on.
func review(changes []share.Change, home string, in io.Reader, out io.Writer, color bool) error {
	if len(changes) == 0 {
		return nil
	}
	fmt.Fprintf(out, "\nFiles changed in the container differ from the host:\n")
	for _, ch := range changes {
		fmt.Fprintf(out, "  %s\n", ch.DisplayName())
	}
	fmt.Fprintf(out, "\n%s.\n", reviewHelp)
	answers := bufio.NewReader(in)
	applyAll := false
	for _, ch := range changes {
		if !applyAll {
			diff, err := ch.Diff()
			if err != nil {
				return err
			}
			if color {
				diff = share.ColorDiff(diff)
			}
			fmt.Fprintf(out, "\n%s", diff)
			if ch.InContainer {
				fmt.Fprintf(out, "Save %s on the host? [y/N/a/d] ", ch.DisplayName())
			} else {
				fmt.Fprintf(out, "Remove %s from the host? [y/N/a/d] ", ch.DisplayName())
			}
			line, err := answers.ReadString('\n')
			if errors.Is(err, io.EOF) {
				fmt.Fprintln(out)
				return nil
			}
			if err != nil {
				return err
			}
			switch parseAnswer(line) {
			case no:
				continue
			case none:
				return nil
			case all:
				applyAll = true
			}
		}
		apply(ch, home, out)
	}
	return nil
}

// apply saves the change in home and reports it to out, or warns when it
// cannot be saved.
func apply(ch share.Change, home string, out io.Writer) {
	if err := ch.Save(home); err != nil {
		warn(errors.New(share.Escape(fmt.Sprintf("save ~/%s: %v", ch.Name, err))))
		return
	}
	if ch.InContainer {
		fmt.Fprintf(out, "Saved %s\n", ch.DisplayName())
	} else {
		fmt.Fprintf(out, "Removed %s\n", ch.DisplayName())
	}
}

// parseAnswer returns the answer a line typed at a review question gives:
// y or yes, a or all, d or none, and no for anything else.
func parseAnswer(line string) answer {
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return yes
	case "a", "all":
		return all
	case "d", "none":
		return none
	}
	return no
}
