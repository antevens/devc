package claude

import (
	"regexp"
	"testing"
)

func TestSessionID(t *testing.T) {
	// Python: uuid.uuid5(uuid.UUID("6130e077-fe51-41c9-97ad-0f3bf166ddf6"), name)
	if got, want := SessionID("review github.com/owner/repo#12"), "3239456f-8eb3-5135-b281-b5bce89a49f7"; got != want {
		t.Errorf("SessionID = %s, want %s", got, want)
	}
	uuid := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-5[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	for _, name := range []string{"", "review gitlab.com/group/repo!12", "review github.com/owner/repo#13"} {
		if id := SessionID(name); !uuid.MatchString(id) {
			t.Errorf("SessionID(%q) = %s, not a version 5 UUID", name, id)
		}
	}
	if SessionID("review github.com/owner/repo#12") == SessionID("review github.com/owner/repo#13") {
		t.Error("different names give the same session")
	}
}
