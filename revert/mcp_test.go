package revert

import (
	"fmt"
	"testing"

	"github.com/Kong/ai-deck-converter/convert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// mcpGatedSourceDeck is what the forward converter emits for a key-auth
// protected listener over one conversion-only source: the listener carries the
// key-auth, the source only the generated toolset gate, joined by the
// listener's bucket tag.
const mcpGatedSourceDeck = `
_format_version: "3.0"
services:
  - name: toolset-a
    host: localhost
    routes:
      - name: toolset-a-route
        paths: [/mcp/a]
        plugins:
          - name: ai-mcp-proxy
            config:
              mode: conversion-only
              tools:
                - name: report-a
                  description: Get a report
                  method: GET
                  path: /report
            tags: [mcp-listener:aggregate-id]
          - name: pre-function
            config:
              access:
                - |
                  local addr = ngx.var.server_addr or ""
                  if addr:sub(1, 5) ~= "unix:" then
                    return ngx.exit(ngx.HTTP_NOT_FOUND)
                  end
            tags: [aigw-generated:mcp-toolset-gate]
  - name: aggregate
    host: localhost
    routes:
      - name: aggregate-route
        paths: [/mcp/aggregate]
        plugins:
          - name: ai-mcp-proxy
            config:
              mode: listener
              server:
                tag: mcp-listener:aggregate-id
          - name: key-auth
            config:
              key_names: [apikey]
`

type revertedMCP struct {
	AuthStrategies []struct {
		Name string `yaml:"name"`
	} `yaml:"auth_strategies"`
	MCPServers []struct {
		Name   string `yaml:"name"`
		Type   string `yaml:"type"`
		Access struct {
			AuthStrategies []string `yaml:"auth_strategies"`
		} `yaml:"access"`
		Policies []string `yaml:"policies"`
	} `yaml:"mcp_servers"`
}

func revertMCPDoc(t *testing.T, deck string) revertedMCP {
	t.Helper()
	out, warnings, err := Revert([]byte(deck), Options{})
	require.NoError(t, err)
	require.Empty(t, warnings)
	var doc revertedMCP
	require.NoError(t, yaml.Unmarshal(out, &doc))
	return doc
}

func TestToolsetGateIsNotAPolicy(t *testing.T) {
	doc := revertMCPDoc(t, mcpGatedSourceDeck)
	require.Len(t, doc.MCPServers, 2)

	byName := map[string]int{}
	for i, m := range doc.MCPServers {
		byName[m.Name] = i
	}
	source := doc.MCPServers[byName["toolset-a"]]
	listener := doc.MCPServers[byName["aggregate"]]

	// The gate is derived from the conversion-only type, so it comes back as
	// nothing at all; convert puts it back on the route.
	require.Equal(t, "conversion-only", source.Type)
	require.Empty(t, source.Access.AuthStrategies)
	require.Empty(t, source.Policies, "the generated gate must not become a policy")
	require.Len(t, listener.Access.AuthStrategies, 1)
}

// mcpSourceOwnAuthDeck is a hand-written config: the conversion-only source
// carries a key-auth of its own. (Configs from older converter versions, which
// copied the listener's access onto its sources, have the same shape.)
const mcpSourceOwnAuthDeck = `
_format_version: "3.0"
services:
  - name: toolset-a
    host: localhost
    routes:
      - name: toolset-a-route
        paths: [/mcp/a]
        plugins:
          - name: ai-mcp-proxy
            config:
              mode: conversion-only
            tags: [mcp-listener:aggregate-id]
          - name: key-auth
            config:
              key_names: [source-only-key]
  - name: aggregate
    host: localhost
    routes:
      - name: aggregate-route
        paths: [/mcp/aggregate]
        plugins:
          - name: ai-mcp-proxy
            config:
              mode: listener
              server:
                tag: mcp-listener:aggregate-id
          - name: key-auth
            config:
              key_names: [apikey]
`

func TestSourceOwnAuthBecomesAPolicyNotAccess(t *testing.T) {
	out, warnings, err := Revert([]byte(mcpSourceOwnAuthDeck), Options{})
	require.NoError(t, err)
	require.Empty(t, warnings)

	var doc struct {
		Policies []struct {
			Name string `yaml:"name"`
			Type string `yaml:"type"`
		} `yaml:"policies"`
		MCPServers []struct {
			Name   string `yaml:"name"`
			Type   string `yaml:"type"`
			Access struct {
				AuthStrategies []string `yaml:"auth_strategies"`
			} `yaml:"access"`
			Policies []string `yaml:"policies"`
		} `yaml:"mcp_servers"`
	}
	require.NoError(t, yaml.Unmarshal(out, &doc))

	byName := map[string]int{}
	for i, m := range doc.MCPServers {
		byName[m.Name] = i
	}
	source := doc.MCPServers[byName["toolset-a"]]

	// Auth a listener did not propagate is still the source's own, but it
	// cannot come back as access: only listener modes may declare that. A
	// policy carries it instead, and convert puts a policy back on this same
	// route.
	require.Equal(t, "conversion-only", source.Type)
	require.Empty(t, source.Access.AuthStrategies)
	require.Len(t, source.Policies, 1)
	require.Len(t, doc.Policies, 1)
	require.Equal(t, "key-auth", doc.Policies[0].Type)

	// The point of all of it: the reverted document converts. Lifting the
	// plugin into access.auth_strategies made this a hard error.
	result, err := convert.Convert(out, latestConvertOptions)
	require.NoError(t, err)
	require.False(t, result.HasErrors(), "issues: %v", result.Issues)
}

// mcpHandWrittenPreFunctionDeck is a hand-written config: the conversion-only
// source carries a pre-function without the gate's tag.
const mcpHandWrittenPreFunctionDeck = `
_format_version: "3.0"
services:
  - name: toolset-a
    host: localhost
    routes:
      - name: toolset-a-route
        paths: [/mcp/a]
        plugins:
          - name: ai-mcp-proxy
            config:
              mode: conversion-only
              tools:
                - name: report-a
                  description: Get a report
                  method: GET
                  path: /report
            tags: [mcp-listener:aggregate-id]
          - name: pre-function
            config:
              access:
                - kong.log.notice("hello")
  - name: aggregate
    host: localhost
    routes:
      - name: aggregate-route
        paths: [/mcp/aggregate]
        plugins:
          - name: ai-mcp-proxy
            config:
              mode: listener
              server:
                tag: mcp-listener:aggregate-id
`

func TestUntaggedPreFunctionOnSourceIsAPolicy(t *testing.T) {
	doc := revertMCPDoc(t, mcpHandWrittenPreFunctionDeck)

	byName := map[string]int{}
	for i, m := range doc.MCPServers {
		byName[m.Name] = i
	}
	source := doc.MCPServers[byName["toolset-a"]]

	// Only the tagged gate is generated; a user's own pre-function survives.
	require.Equal(t, "conversion-only", source.Type)
	require.Len(t, source.Policies, 1)

	// Faithful, but not convertible: convert would have to put the gate next
	// to this policy, and Kong allows one pre-function per route, so it refuses
	// rather than emit a config Kong rejects.
	out, _, err := Revert([]byte(mcpHandWrittenPreFunctionDeck), Options{})
	require.NoError(t, err)
	result, err := convert.Convert(out, latestConvertOptions)
	require.NoError(t, err)
	require.Len(t, result.Issues, 1)
	require.Equal(t, convert.Error, result.Issues[0].Severity)
	require.Contains(t, result.Issues[0].Reason, `MCP server "toolset-a" is conversion-only`)
}

// TestMCPACLPluginOnlyLiftsOnListenerTypes checks that a route acl plugin
// becomes access.acls on a listener type. On a source type, revert drops it
// with a warning. convert rejects access.acls there.
func TestMCPACLPluginOnlyLiftsOnListenerTypes(t *testing.T) {
	const deck = `
_format_version: "3.0"
services:
  - name: %s
    host: localhost
    routes:
      - name: %s-route
        paths: [/mcp/%s]
        plugins:
          - name: ai-mcp-proxy
            config:
              mode: %s
              default_acl:
                - allow: [premium]
          - name: acl
            config:
              allow: [agents]
              include_consumer_groups: true
`
	type mcpACLs struct {
		MCPServers []struct {
			Access struct {
				ACLs struct {
					Allow []string `yaml:"allow"`
				} `yaml:"acls"`
				DefaultToolACLs struct {
					Allow []string `yaml:"allow"`
				} `yaml:"default_tool_acls"`
			} `yaml:"access"`
		} `yaml:"mcp_servers"`
	}
	cases := []struct {
		mode     string
		lifted   bool
		warnings int
	}{
		{mode: "conversion-listener", lifted: true},
		{mode: "upstream-server", warnings: 1},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			name := "srv"
			out, warnings, err := Revert([]byte(fmt.Sprintf(deck, name, name, name, tc.mode)), Options{})
			require.NoError(t, err)
			require.Len(t, warnings, tc.warnings)
			var doc mcpACLs
			require.NoError(t, yaml.Unmarshal(out, &doc))
			require.Len(t, doc.MCPServers, 1)
			access := doc.MCPServers[0].Access
			require.Equal(t, []string{"premium"}, access.DefaultToolACLs.Allow)
			if tc.lifted {
				require.Equal(t, []string{"agents"}, access.ACLs.Allow)
			} else {
				require.Empty(t, access.ACLs.Allow)
			}
		})
	}
}

// TestRevertMCPRouteNameImplicit checks which Kong route names revert as an
// implicit MCP route name. The old and the new defaults come back with no
// name, so they reconvert to the current default. An explicit name is kept.
func TestRevertMCPRouteNameImplicit(t *testing.T) {
	cases := []struct {
		name      string
		routeName string
		wantName  string
	}{
		{name: "new default", routeName: "flights-mcp", wantName: ""},
		{name: "old default", routeName: "flights-mcp-route", wantName: ""},
		{name: "explicit", routeName: "bookings", wantName: "bookings"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, warnings, err := revertYAML(t, []byte(fmt.Sprintf(`_format_version: "3.0"
services:
  - name: flights-mcp
    url: https://example.test
    routes:
      - name: %s
        paths: [/mcp/flights]
        plugins:
          - name: ai-mcp-proxy
            config:
              mode: conversion-listener
`, tc.routeName)), Options{})
			require.NoError(t, err)
			require.Empty(t, warnings)
			require.Len(t, doc.MCPServers, 1)
			require.Equal(t, tc.wantName, doc.MCPServers[0].Config.Route.Name)
		})
	}
}

// TestRevertAgentRouteNameImplicit checks that only the default <agent>-route
// comes back without a name. An agent route explicitly named <agent> stays
// explicit.
func TestRevertAgentRouteNameImplicit(t *testing.T) {
	cases := []struct {
		name      string
		routeName string
		wantName  string
	}{
		{name: "default", routeName: "booking-route", wantName: ""},
		{name: "explicit bare", routeName: "booking", wantName: "booking"},
		{name: "explicit custom", routeName: "chat", wantName: "chat"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, warnings, err := revertYAML(t, []byte(fmt.Sprintf(`_format_version: "3.0"
services:
  - name: booking
    url: https://example.test
    routes:
      - name: %s
        paths: [/agents/booking]
`, tc.routeName)), Options{})
			require.NoError(t, err)
			require.Empty(t, warnings)
			require.Len(t, doc.Agents, 1)
			require.Equal(t, tc.wantName, doc.Agents[0].Config.Route.Name)
		})
	}
}
