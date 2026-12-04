package aimap

import "testing"

func TestAnchorPath(t *testing.T) {
	for path, want := range map[string]string{
		"/budgets":                   `~/budgets/?$`,
		"/.well-known/budget-status": `~/\.well-known/budget-status/?$`,
		"/v1/models":                 `~/v1/models/?$`,
	} {
		if got := AnchorPath(path); got != want {
			t.Errorf("AnchorPath(%q) = %q, want %q", path, got, want)
		}
	}
}
