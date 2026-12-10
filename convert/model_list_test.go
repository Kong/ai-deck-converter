package convert

import (
	"testing"

	"github.com/Kong/ai-deck-converter/internal/aigw"
	"github.com/stretchr/testify/require"
)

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

func TestModelListRejectsUnknownProvider(t *testing.T) {
	c := &Converter{}
	st := &modelPass{listRoutes: map[string]*modelListRoute{}}
	m := &aigw.Model{Name: "m1"}
	hits := []modelListHit{{base: "/", format: "openai", provider: "acme", target: 0, targetName: "gpt-4o"}}

	err := c.addModelListHits(st, m, []string{"gpt-4o"}, hits, nil)

	require.ErrorIs(t, err, errSkipEntity)
	requireIssue(t, c.issues, Error, ConfigFieldInvalid, kindModel, "m1", "targets[0].provider")
}

func TestModelListFoldsProviderCase(t *testing.T) {
	c := &Converter{}
	st := &modelPass{listRoutes: map[string]*modelListRoute{}}
	m := &aigw.Model{Name: "m1"}
	hits := []modelListHit{{base: "/", format: "openai", provider: "OpenAI", target: 0, targetName: "gpt-4o"}}

	require.NoError(t, c.addModelListHits(st, m, []string{"gpt-4o"}, hits, nil))

	require.Len(t, st.listOrder, 1)
	entries := st.listRoutes[st.listOrder[0]].entries
	require.Len(t, entries, 1)
	require.Equal(t, []string{"openai"}, entries[0].providers)
}
