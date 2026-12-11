package claude

import (
	"bytes"
	"crypto/sha1"
	"fmt"

	"github.com/antevens/devc/internal/container"
)

// sessionNamespace is the UUID namespace of SessionID,
// 6130e077-fe51-41c9-97ad-0f3bf166ddf6.
var sessionNamespace = [16]byte{0x61, 0x30, 0xe0, 0x77, 0xfe, 0x51, 0x41, 0xc9, 0x97, 0xad, 0x0f, 0x3b, 0xf1, 0x66, 0xdd, 0xf6}

// SessionID returns the claude session ID of name: a name-based UUID,
// version 5 of RFC 9562, so that a name always gives the same session.
func SessionID(name string) string {
	h := sha1.New()
	h.Write(sessionNamespace[:])
	h.Write([]byte(name))
	sum := h.Sum(nil)
	sum[6] = sum[6]&0x0f | 0x50
	sum[8] = sum[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// HasSession reports whether the container has the transcript of the claude
// session with the ID in ~/.claude/projects, which holds a directory of
// transcripts for each working directory.
func HasSession(c *container.Container, id string) (bool, error) {
	// The trailing slash follows ~/.claude/projects when it links to the
	// state volume.
	script := `test ! -d "$1" || find "$1/" -mindepth 2 -maxdepth 2 -name "$2.jsonl" -print -quit`
	out, err := c.Output(c.User, "sh", "-c", script, "sh", c.Home+"/.claude/projects", id)
	if err != nil {
		return false, fmt.Errorf("look for claude session %s in the container: %w", id, err)
	}
	return len(bytes.TrimSpace(out)) > 0, nil
}
