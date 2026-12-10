package convert

import "testing"

func TestAgentCoversPath(t *testing.T) {
	for name, tc := range map[string]struct {
		paths []string
		want  bool
	}{
		"no paths":        {nil, true},
		"equal":           {[]string{"/claude-code/v1/models"}, true},
		"prefix":          {[]string{"/claude-code"}, true},
		"other path":      {[]string{"/agents"}, false},
		"matching regex":  {[]string{`~/claude-code/v1/models$`}, true},
		"other regex":     {[]string{`~/agents/[^/]+$`}, false},
		"invalid for RE2": {[]string{`~/claude-code(?=x)`}, true},
	} {
		t.Run(name, func(t *testing.T) {
			if got := agentCoversPath(tc.paths, "/claude-code/v1/models"); got != tc.want {
				t.Errorf("agentCoversPath(%v) = %v, want %v", tc.paths, got, tc.want)
			}
		})
	}
}
