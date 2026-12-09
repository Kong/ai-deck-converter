package convert

import (
	"testing"

	publicaigw "github.com/Kong/ai-deck-converter/aigw"
	"github.com/Kong/ai-deck-converter/internal/aimap"
	"github.com/stretchr/testify/require"
)

func resolveFor(t *testing.T, src string) *Converter {
	t.Helper()
	doc, err := publicaigw.Parse([]byte(src))
	require.NoError(t, err)
	c := newConverter(doc, Options{})
	c.buildRegistries()
	c.resolveRoutes()
	return c
}

func issueNames(c *Converter, code ConversionIssueCode) []string {
	var names []string
	for _, issue := range c.issues {
		if issue.Code == code {
			names = append(names, issue.Source.Name)
		}
	}
	return names
}

const routeBase = `
routes:
  - name: r
    config: {paths: [/ai], tags: [t1]}
`

func TestResolveRoutesEffectiveCopies(t *testing.T) {
	c := resolveFor(t, routeBase+`
models:
  - {name: a, config: {route: {ref: r, model: {values: [x]}}}}
  - {name: b, config: {route: {ref: r}}}
`)
	require.Empty(t, c.issues)
	require.Len(t, c.src.Models, 2)
	a, b := c.src.Models[0].Config.Route, c.src.Models[1].Config.Route
	require.Empty(t, a.Ref)
	require.Equal(t, []string{"/ai"}, a.Paths)
	require.Equal(t, []string{"x"}, a.Model.Values)
	require.Empty(t, b.Model.Values)

	a.Paths[0], a.Tags[0] = "/changed", "changed"
	require.Equal(t, []string{"/ai"}, b.Paths)
	require.Equal(t, []string{"t1"}, b.Tags)
	require.Equal(t, []string{"/ai"}, c.routes["r"].Config.Paths)
	require.Equal(t, "r", c.entityRouteName(kindModel, "a"))
}

func TestResolveRoutesNamesMCPAndAgentRoutes(t *testing.T) {
	c := resolveFor(t, `
routes:
  - {name: mr, config: {paths: [/mcp]}}
  - {name: ar, config: {paths: [/agent]}}
mcp_servers:
  - {name: m, config: {route: {ref: mr}}}
agents:
  - {name: a, config: {route: {ref: ar}}}
`)
	require.Empty(t, c.issues)
	require.Equal(t, "mr", c.src.MCPServers[0].Config.Route.Name)
	require.Equal(t, "ar", c.src.Agents[0].Config.Route.Name)
}

func TestResolveRoutesClaimOrder(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		kept    int
		invalid []string
	}{
		{"V2 models first", `
models:
  - {name: m, config: {route: {ref: r}}}
mcp_servers:
  - {name: s, config: {route: {ref: r}}}
agents:
  - {name: a, config: {route: {ref: r}}}
`, 1, []string{"s", "a"}},
		{"V3 mcp", `
mcp_servers:
  - {name: s1, config: {route: {ref: r}}}
  - {name: s2, config: {route: {ref: r}}}
`, 1, []string{"s2"}},
		{"V3 agent", `
agents:
  - {name: a1, config: {route: {ref: r}}}
  - {name: a2, config: {route: {ref: r}}}
`, 1, []string{"a2"}},
		{"V4", `
models:
  - {name: p1, formats: [{type: passthrough}], config: {route: {ref: r}}}
  - {name: p2, formats: [{type: passthrough}], config: {route: {ref: r}}}
`, 1, []string{"p2"}},
		{"V5 passthrough first", `
models:
  - {name: p, formats: [{type: passthrough}], config: {route: {ref: r}}}
  - {name: o, formats: [{type: openai}], config: {route: {ref: r}}}
`, 1, []string{"o"}},
		{"V5 passthrough last", `
models:
  - {name: o, formats: [{type: openai}], config: {route: {ref: r}}}
  - {name: p, formats: [{type: passthrough}], config: {route: {ref: r}}}
`, 1, []string{"p"}},
		{"V11 set comparison", `
models:
  - {name: a, access: {auth_strategies: [x, y]}, config: {route: {ref: r}}}
  - {name: b, access: {auth_strategies: [y, x, x]}, config: {route: {ref: r}}}
  - {name: c, access: {auth_strategies: [x]}, config: {route: {ref: r}}}
`, 2, []string{"c"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := resolveFor(t, routeBase+tt.src)
			require.Equal(t, tt.invalid, issueNames(c, ConfigFieldInvalid))
			require.Equal(t, tt.kept, len(c.src.Models)+len(c.src.MCPServers)+len(c.src.Agents))
		})
	}
}

func TestResolveRoutesV6OnlyForMCPServers(t *testing.T) {
	c := resolveFor(t, `
routes:
  - {name: bare, config: {protocols: [http]}}
mcp_servers:
  - {name: s, config: {route: {ref: bare}}}
agents:
  - {name: a, config: {route: {ref: bare}}}
`)
	require.Equal(t, []string{"s"}, issueNames(c, ConfigFieldInvalid))
	require.Len(t, c.src.Agents, 1)
	require.Empty(t, c.src.MCPServers)
}

func TestResolveRoutesDisabledRouteIsSilent(t *testing.T) {
	c := resolveFor(t, `
routes:
  - {name: r, enabled: false, config: {paths: [/ai]}}
models:
  - {name: a, config: {route: {ref: r}}}
  - {name: b, config: {paths: [/inline]}}
`)
	require.Empty(t, c.issues)
	require.Len(t, c.src.Models, 1)
	require.Equal(t, "b", c.src.Models[0].Name)
	require.Empty(t, c.src.Routes)
}

func TestResolveRoutesBelowGate(t *testing.T) {
	doc, err := publicaigw.Parse([]byte(routeBase + `
models:
  - {name: a, config: {route: {ref: r}}}
  - {name: b, config: {route: {paths: [/inline]}}}
`))
	require.NoError(t, err)
	c := newConverter(doc, Options{})
	c.minRuntimeVersion = aimap.Version{Major: 2, Minor: 3}
	c.buildRegistries()
	c.resolveRoutes()
	require.Equal(t, []string{"r", "a"}, issueNames(c, UnsupportedInMinRuntimeVersion))
	require.Len(t, c.src.Models, 1)
	require.Empty(t, c.src.Routes)
}

func TestResolveRoutesSourceStaysStableAfterPass(t *testing.T) {
	c := resolveFor(t, routeBase+`
models:
  - {name: a, config: {route: {ref: r}}}
`)
	before := c.src.Models[0].Config.Route
	c.resolveRoutes()
	require.Equal(t, before, c.src.Models[0].Config.Route)
}

func TestResolveRoutesDisabledModelMakesNoClaim(t *testing.T) {
	c := resolveFor(t, routeBase+`
models:
  - name: off
    enabled: false
    formats: [{type: passthrough}]
    config: {route: {ref: r}}
  - name: on
    formats: [{type: passthrough}]
    config: {route: {ref: r}}
`)
	require.Empty(t, c.issues)
	require.Len(t, c.src.Models, 2)
	require.Equal(t, "r", c.entityRouteName(kindModel, "on"))
	require.Empty(t, c.entityRouteName(kindModel, "off"))
	require.Equal(t, []string{"/ai"}, c.src.Models[1].Config.Route.Paths)
}
