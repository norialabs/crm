package reach

import "testing"

func TestOnlyHeadersThatCannotAddRecipientsPass(t *testing.T) {
	for name, want := range map[string]bool{
		"List-Unsubscribe":      true,
		"list-unsubscribe-post": true,
		"X-Workspace":           true,
		"Bcc":                   false,
		"Reply-To":              false,
	} {
		if got := allowedHeader(name); got != want {
			t.Errorf("allowedHeader(%q) = %v, want %v", name, got, want)
		}
	}
}
