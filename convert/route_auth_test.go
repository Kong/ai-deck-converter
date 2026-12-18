package convert

import (
	"testing"

	"github.com/Kong/ai-deck-converter/internal/aigw"
	"github.com/Kong/ai-deck-converter/internal/kong"
	"github.com/stretchr/testify/require"
)

func routeAuthConverter(route aigw.Route, models ...aigw.Model) *Converter {
	c := newConverter(&aigw.Document{Routes: []aigw.Route{route}, Models: models}, Options{})
	c.rebuildRoutes()
	return c
}

func modelUsers(models ...aigw.Model) []routeUser {
	var users []routeUser
	for i, m := range models {
		users = append(users, routeUser{kindModel, i, m.Name, "public"})
	}
	return users
}

func TestApplyRouteAuthGivesEntityTheRouteSet(t *testing.T) {
	models := []aigw.Model{
		{Name: "inherits"},
		{Name: "equal", Access: aigw.ModelAccess{AuthStrategies: []string{"b", "a"}}},
	}
	c := routeAuthConverter(aigw.Route{Name: "public", Access: aigw.RouteAccess{AuthStrategies: []string{"a", "b"}}},
		models...)
	removed := map[routeUser]bool{}

	kept := c.applyRouteAuth(modelUsers(models...), removed)

	require.Len(t, kept, 2)
	require.Empty(t, removed)
	require.Equal(t, []string{"a", "b"}, c.src.Models[0].Access.AuthStrategies)
	require.Empty(t, c.issues)
}

func TestApplyRouteAuthRemovesEntityWithDifferentSet(t *testing.T) {
	models := []aigw.Model{{Name: "other", Access: aigw.ModelAccess{AuthStrategies: []string{"b"}}}}
	c := routeAuthConverter(aigw.Route{Name: "public", Access: aigw.RouteAccess{AuthStrategies: []string{"a"}}},
		models...)
	removed := map[routeUser]bool{}

	kept := c.applyRouteAuth(modelUsers(models...), removed)

	require.Empty(t, kept)
	require.Len(t, removed, 1)
	require.Len(t, c.issues, 1)
	require.Equal(t, ConfigFieldInvalid, c.issues[0].Code)
}

func TestApplyRouteAuthLeavesRouteWithoutStrategiesAlone(t *testing.T) {
	models := []aigw.Model{{Name: "own", Access: aigw.ModelAccess{AuthStrategies: []string{"b"}}}}
	c := routeAuthConverter(aigw.Route{Name: "public"}, models...)

	kept := c.applyRouteAuth(modelUsers(models...), map[routeUser]bool{})

	require.Len(t, kept, 1)
	require.Equal(t, []string{"b"}, c.src.Models[0].Access.AuthStrategies)
}

func TestApplyRouteAuthRejectsManyStrategiesForAgentAndMCP(t *testing.T) {
	c := newConverter(&aigw.Document{
		Routes:     []aigw.Route{{Name: "public", Access: aigw.RouteAccess{AuthStrategies: []string{"a", "b"}}}},
		Agents:     []aigw.Agent{{Name: "agent"}},
		MCPServers: []aigw.MCPServer{{Name: "mcp"}},
	}, Options{})
	c.rebuildRoutes()
	users := []routeUser{{kindAgent, 0, "agent", "public"}, {kindMCPServer, 0, "mcp", "public"}}
	removed := map[routeUser]bool{}

	kept := c.applyRouteAuth(users, removed)

	require.Empty(t, kept)
	require.Len(t, removed, 2)
	require.Len(t, c.issues, 2)
}

func TestApplyRouteAuthAllowsManyStrategiesForModels(t *testing.T) {
	models := []aigw.Model{{Name: "m"}}
	c := routeAuthConverter(aigw.Route{Name: "public", Access: aigw.RouteAccess{AuthStrategies: []string{"a", "b"}}},
		models...)

	require.Len(t, c.applyRouteAuth(modelUsers(models...), map[routeUser]bool{}), 1)
}

func TestTagRouteAuthTagsOnlyAuthPlugins(t *testing.T) {
	c := routeAuthConverter(aigw.Route{Name: "public", Access: aigw.RouteAccess{AuthStrategies: []string{"a"}}})
	c.entityRoutes[entityRouteKey(kindModel, "m")] = "public"
	plugins := []kong.Plugin{{Name: "key-auth"}, {Name: "rate-limiting"}}

	c.tagRouteAuth(kindModel, "m", plugins)

	require.Equal(t, []string{"ai-gateway-route-policy:public"}, plugins[0].Tags)
	require.Empty(t, plugins[1].Tags)
}

func TestTagRouteAuthSkipsEntityWithoutRouteStrategies(t *testing.T) {
	c := routeAuthConverter(aigw.Route{Name: "public"})
	c.entityRoutes[entityRouteKey(kindModel, "m")] = "public"
	plugins := []kong.Plugin{{Name: "key-auth"}}

	c.tagRouteAuth(kindModel, "m", plugins)

	require.Empty(t, plugins[0].Tags)
}
