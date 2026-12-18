package convert

import (
	"testing"

	"github.com/Kong/ai-deck-converter/internal/aigw"
	"github.com/Kong/ai-deck-converter/internal/kong"
	"github.com/stretchr/testify/require"
)

func names(plugins []kong.Plugin) []string {
	var out []string
	for _, p := range plugins {
		out = append(out, p.Name)
	}
	return out
}

func TestMergeRouteGuardsEntityReplacesSameName(t *testing.T) {
	entity := []kong.Plugin{{Name: "rate-limiting"}}
	route := []kong.Plugin{{Name: "rate-limiting"}, {Name: "request-size-limiting"}}

	merged, clones := mergeRouteGuards(entity, nil, route, nil, false)

	require.Equal(t, []string{"rate-limiting", "request-size-limiting"}, names(merged))
	require.Empty(t, clones)
}

func TestMergeRouteGuardsCloneHasOtherPriority(t *testing.T) {
	clone := postAIClone{name: "response-transformer-post-ai", base: "response-transformer"}
	entity := []kong.Plugin{{Name: "response-transformer"}}
	route := []kong.Plugin{{Name: "response-transformer"}}

	// The entity plugin is cloned and the Route plugin is not, so both run.
	merged, clones := mergeRouteGuards(entity, map[int]postAIClone{0: clone}, route, nil, false)
	require.Len(t, merged, 2)
	require.Equal(t, map[int]postAIClone{0: clone}, clones)

	// Both are cloned, so they share one priority and the entity wins.
	merged, clones = mergeRouteGuards(entity, map[int]postAIClone{0: clone}, route, map[int]postAIClone{0: clone}, false)
	require.Len(t, merged, 1)
	require.Equal(t, map[int]postAIClone{0: clone}, clones)
}

func TestMergeRouteGuardsClonesFollowRoutePluginIndex(t *testing.T) {
	clone := postAIClone{name: "response-transformer-post-ai", base: "response-transformer"}
	entity := []kong.Plugin{{Name: "acl"}}
	route := []kong.Plugin{{Name: "acl"}, {Name: "response-transformer"}}

	merged, clones := mergeRouteGuards(entity, nil, route, map[int]postAIClone{1: clone}, false)

	require.Equal(t, []string{"acl", "response-transformer"}, names(merged))
	require.Equal(t, map[int]postAIClone{1: clone}, clones)
}

func TestMergeRouteGuardsWebSocketKeepsBaseName(t *testing.T) {
	clone := postAIClone{name: "response-transformer-post-ai", base: "response-transformer"}
	entity := []kong.Plugin{{Name: "response-transformer"}}
	route := []kong.Plugin{{Name: "response-transformer"}}

	merged, _ := mergeRouteGuards(entity, map[int]postAIClone{0: clone}, route, nil, true)

	require.Len(t, merged, 1)
}

func TestCheckRoutePoliciesRemovesInvalidReferences(t *testing.T) {
	c := newConverter(&aigw.Document{}, Options{})
	c.policies = map[string]*aigw.Policy{
		"limit": {Name: "limit", Type: "rate-limiting"},
		"keys":  {Name: "keys", Type: "key-auth"},
	}
	route := aigw.Route{Name: "public", Policies: []string{"limit", "missing", "keys"}}

	kept := c.checkRoutePolicies(issueSource(kindRoute, "public"), route)

	require.Equal(t, []string{"limit"}, kept)
	require.Len(t, c.issues, 2)
	require.Equal(t, UndefinedReference, c.issues[0].Code)
	require.Equal(t, ConfigFieldInvalid, c.issues[1].Code)
}
