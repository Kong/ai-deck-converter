package convert

import (
	"fmt"
	"slices"

	"github.com/Kong/ai-deck-converter/internal/aigw"
	"github.com/Kong/ai-deck-converter/internal/aimap"
	"github.com/Kong/ai-deck-converter/internal/kong"
	"gopkg.in/yaml.v3"
)

// routeUser is an entity that refers to a Route with config.route.ref.
type routeUser struct {
	kind  string
	index int
	name  string
	ref   string
}

// routeClaim holds the entities that use one Route.
type routeClaim struct {
	kind   string
	holder string
	models []*aigw.Model
}

func entityRouteKey(kind, name string) string { return kind + "\x00" + name }

// resolveRoutes replaces each config.route.ref with the effective route.
// It removes each Route and entity that cannot convert. It changes c.src, so
// it runs once, before the first model pass.
func (c *Converter) resolveRoutes() {
	c.dropReservedRouteTags()
	users := c.routeUsers()
	removed := map[routeUser]bool{}

	c.checkRoutes()
	users = c.checkRouteRefs(users, removed)
	users = c.dropDisabledRoutes(users, removed)
	users = c.applyRouteAuth(users, removed)
	c.claimRoutes(users, removed)
	c.removeRouteUsers(removed)
	c.applyEffectiveRoutes(c.routeUsers())
}

// dropReservedRouteTags removes the reserved route tag prefix from the inline
// route tags of each entity. Revert would else read such a tag as a Route.
func (c *Converter) dropReservedRouteTags() {
	drop := func(kind, name string, tags *[]string) {
		if !slices.ContainsFunc(*tags, aimap.IsRouteTag) {
			return
		}
		c.warn(issueSource(kind, name).at("config.route.tags"), ConfigFieldDropped,
			"%s %q sets a route tag with the prefix %q. The converter uses this prefix for its own tag.",
			kind, name, "ai-gateway-route:")
		*tags = slices.DeleteFunc(slices.Clone(*tags), aimap.IsRouteTag)
	}
	for i := range c.src.Models {
		drop(kindModel, c.src.Models[i].Name, &c.src.Models[i].Config.Route.Tags)
	}
	for i := range c.src.MCPServers {
		drop(kindMCPServer, c.src.MCPServers[i].Name, &c.src.MCPServers[i].Config.Route.Tags)
	}
	for i := range c.src.Agents {
		drop(kindAgent, c.src.Agents[i].Name, &c.src.Agents[i].Config.Route.Tags)
	}
}

// routeUsers returns each model, MCP server, and agent with a ref, in the
// order that run converts them. It skips a disabled model, which makes no output.
func (c *Converter) routeUsers() []routeUser {
	var users []routeUser
	for i := range c.src.Models {
		m := &c.src.Models[i]
		if m.Config.Route.Ref != "" && !isDisabled(m) {
			users = append(users, routeUser{kindModel, i, m.Name, m.Config.Route.Ref})
		}
	}
	for i, m := range c.src.MCPServers {
		if m.Config.Route.Ref != "" {
			users = append(users, routeUser{kindMCPServer, i, m.Name, m.Config.Route.Ref})
		}
	}
	for i, a := range c.src.Agents {
		if a.Config.Route.Ref != "" {
			users = append(users, routeUser{kindAgent, i, a.Name, a.Config.Route.Ref})
		}
	}
	return users
}

// rebuildRoutes makes c.routes from c.src.Routes. The first Route of a name wins.
func (c *Converter) rebuildRoutes() {
	c.routes = map[string]*aigw.Route{}
	for i := range c.src.Routes {
		r := &c.src.Routes[i]
		if _, ok := c.routes[r.Name]; !ok {
			c.routes[r.Name] = r
		}
	}
}

// checkRoutes removes the invalid Routes and fixes the others.
func (c *Converter) checkRoutes() {
	seen := map[string]bool{}
	kept := make([]aigw.Route, 0, len(c.src.Routes))
	for _, r := range c.src.Routes {
		src := issueSource(kindRoute, r.Name)
		if seen[r.Name] {
			c.reportError(src.at("name"), ConfigFieldInvalid, "route %q has the same name as an earlier route", r.Name)
			continue
		}
		seen[r.Name] = true
		if r.Config.Ref != "" {
			c.reportError(src.at("config.ref"), ConfigFieldInvalid,
				"route %q sets config.ref, but a route cannot refer to another route", r.Name)
			continue
		}
		if r.Config.Name != "" {
			c.warn(src.at("config.name"), ConfigFieldIgnored,
				"route %q sets config.name. The name of the route names the Kong routes.", r.Name)
			r.Config.Name = ""
		}
		if slices.ContainsFunc(r.Config.Tags, aimap.IsRouteTag) {
			c.warn(src.at("config.tags"), ConfigFieldDropped,
				"route %q sets a tag with the prefix %q. The converter uses this prefix for its own tag.",
				r.Name, "ai-gateway-route:")
			r.Config.Tags = slices.DeleteFunc(slices.Clone(r.Config.Tags), aimap.IsRouteTag)
		}
		r.Policies = c.checkRoutePolicies(src, r)
		kept = append(kept, r)
	}
	c.src.Routes = kept
	c.rebuildRoutes()
}

// checkRoutePolicies returns the policy references of r that a Route can use.
// It reports an error for each reference it removes.
func (c *Converter) checkRoutePolicies(src ConversionIssueSource, r aigw.Route) []string {
	var kept []string
	for i, ref := range r.Policies {
		field := fmt.Sprintf("policies[%d]", i)
		p := c.policies[ref]
		switch {
		case p == nil:
			c.reportError(src.at(field), UndefinedReference, "route %q: unknown policy reference %q", r.Name, ref)
		case authPolicyTypes[p.Type]:
			c.reportError(src.at(field), ConfigFieldInvalid,
				"route %q: policy %q has type %q, but authentication policies cannot be applied to a route via policies",
				r.Name, ref, p.Type)
		default:
			kept = append(kept, ref)
		}
	}
	return kept
}

// routePolicyPlugins returns the plugins of the policies of the Route that the
// entity uses. It returns nil for an entity without a Route.
func (c *Converter) routePolicyPlugins(kind, name string) []kong.Plugin {
	route := c.routes[c.entityRouteName(kind, name)]
	if route == nil || len(route.Policies) == 0 {
		return nil
	}
	plugins, _ := c.scopedPlugins(issueSource(kindRoute, route.Name), route.Policies, aigw.ACLs{})
	for i := range plugins {
		plugins[i].Tags = append(slices.Clone(plugins[i].Tags), aimap.EncodeRoutePolicy(route.Name))
	}
	return plugins
}

// routeGuardSet holds the plugins of an entity and of its Route, with the
// clones that each set needs.
type routeGuardSet struct {
	entity, route             []kong.Plugin
	entityClones, routeClones map[int]postAIClone
	fkScoped                  bool
}

// finalPluginName returns the name a plugin has in the output. A clone has
// another priority, so it has another name. A WebSocket route has no clones.
func finalPluginName(p kong.Plugin, clone postAIClone, cloned, websocket bool) string {
	if cloned && !websocket {
		return clone.name
	}
	return p.Name
}

// mergeRouteGuards adds the plugins of the Route to the plugins of the entity
// for a route that has no model scope. An entity plugin replaces a Route
// plugin of the same final name.
func mergeRouteGuards(
	entity []kong.Plugin, entityClones map[int]postAIClone,
	route []kong.Plugin, routeClones map[int]postAIClone, websocket bool,
) ([]kong.Plugin, map[int]postAIClone) {
	taken := map[string]bool{}
	for k, p := range entity {
		clone, cloned := entityClones[k]
		taken[finalPluginName(p, clone, cloned, websocket)] = true
	}
	merged := slices.Clone(entity)
	clones := map[int]postAIClone{}
	for k, v := range entityClones {
		clones[k] = v
	}
	for k, p := range route {
		clone, cloned := routeClones[k]
		if taken[finalPluginName(p, clone, cloned, websocket)] {
			continue
		}
		if cloned {
			clones[len(merged)] = clone
		}
		merged = append(merged, p)
	}
	return merged, clones
}

// routeModelCount returns the number of enabled models that use the Route.
func (c *Converter) routeModelCount(route string) int {
	n := 0
	for _, m := range c.src.Models {
		if c.entityRouteName(kindModel, m.Name) == route && !isDisabled(&m) {
			n++
		}
	}
	return n
}

// routePolicyName returns the name of the policy of a Route plugin.
func routePolicyName(p kong.Plugin) string {
	if p.Source == nil {
		return p.Name
	}
	return p.Source.EntityName
}

// addRouteGuards emits the Route policy plugins on one Kong route of a model.
// A type "model" model keeps both plugins, and Kong picks the one with the
// model scope. A route-only plugin of the entity replaces the Route plugin.
func (c *Converter) addRouteGuards(
	st *modelPass, src ConversionIssueSource, m *aigw.Model, routeName string, g routeGuardSet,
) error {
	protocols, websocket := st.websocketRoutes[routeName]
	routeEntity := c.entityRouteName(kindModel, m.Name)
	for i, rp := range g.route {
		rclone, rcloned := g.routeClones[i]
		final := finalPluginName(rp, rclone, rcloned, websocket)
		replaced := false
		for k, ep := range g.entity {
			eclone, ecloned := g.entityClones[k]
			if finalPluginName(ep, eclone, ecloned, websocket) != final {
				continue
			}
			field := scopedPluginField(m.Policies, ep)
			overlap := func(why string) error {
				return c.fail(src.at(field), ConfigFieldInvalid,
					"model %q: policy %q overlaps policy %q of route %q, and %s",
					m.Name, routePolicyName(ep), routePolicyName(rp), routeEntity, why)
			}
			switch {
			case !g.fkScoped && c.routeModelCount(routeEntity) > 1:
				return overlap("dropping the route policy would also remove it for the other models on route " +
					fmt.Sprintf("%q", routeEntity))
			case !g.fkScoped:
				c.warn(src.at(field), ConfigFieldOverridden,
					"model %q: policy %q replaces policy %q of route %q on the Kong route %q",
					m.Name, routePolicyName(ep), routePolicyName(rp), routeEntity, routeName)
				replaced = true
			case websocket && aimap.SupportsWebSocket(rp.Name):
				return overlap("model policies on a WebSocket route have no ai-model scope, " +
					"so Kong cannot choose between the two plugins")
			case !websocket && c.outranksSelector(ep):
				return overlap("the plugin outranks ai-model-selector, so its model-scoped copy never runs")
			}
		}
		if replaced {
			continue
		}
		if rcloned && !websocket {
			var def *kong.ClonedPlugin
			rp, def = applyPostAIClone(rp, rclone, false)
			st.clonedPlugins[def.Name] = *def
		}
		rp.Route = kong.NewStringRef(routeName)
		if websocket {
			if !aimap.SupportsWebSocket(rp.Name) {
				c.warn(src.at("config.route.ref"), ConfigFieldDropped,
					"policy %q of route %q uses plugin %q, which does not support the ws and wss protocols. "+
						"This plugin will be ignored on the WebSocket route %q.",
					routePolicyName(rp), routeEntity, rp.Name, routeName)
				continue
			}
			rp.Protocols = protocols
		}
		if slices.ContainsFunc(st.guardPlugins, func(o kong.Plugin) bool {
			return o.Name == rp.Name && o.Model == nil && o.Route != nil && *o.Route == *rp.Route
		}) {
			continue
		}
		st.guardPlugins = append(st.guardPlugins, rp)
	}
	return nil
}

// outranksSelector reports whether a custom plugin runs before ai-model-selector.
func (c *Converter) outranksSelector(p kong.Plugin) bool {
	priority, ok := c.customPolicyPriority(p.Name)
	return ok && priority > aimap.AIModelSelectorPriority
}

// withRouteOnlyPolicies adds the Route policy plugins to the plugins of an MCP
// server or agent. The entity is the only entity on its Kong route, so its
// plugin replaces a Route plugin of the same name, with a warning.
func (c *Converter) withRouteOnlyPolicies(
	src ConversionIssueSource, kind, name string, policies []string, entity []kong.Plugin,
) []kong.Plugin {
	routeEntity := c.entityRouteName(kind, name)
	for _, rp := range c.routePolicyPlugins(kind, name) {
		if i := slices.IndexFunc(entity, func(p kong.Plugin) bool { return p.Name == rp.Name }); i >= 0 {
			c.warn(src.at(scopedPluginField(policies, entity[i])), ConfigFieldOverridden,
				"%s %q: policy %q replaces policy %q of route %q",
				kind, name, routePolicyName(entity[i]), routePolicyName(rp), routeEntity)
			continue
		}
		entity = append(entity, rp)
	}
	return entity
}

// entityAuthStrategies returns a pointer to the auth strategy references of a
// model, MCP server, or agent.
func (c *Converter) entityAuthStrategies(u routeUser) *[]string {
	switch u.kind {
	case kindModel:
		return &c.src.Models[u.index].Access.AuthStrategies
	case kindMCPServer:
		return &c.src.MCPServers[u.index].Access.AuthStrategies
	default:
		return &c.src.Agents[u.index].Access.AuthStrategies
	}
}

// applyRouteAuth gives each entity the auth strategies of its Route. An entity
// with another non-empty set is an error (V12). An MCP server or agent cannot
// use a Route with more than one strategy (V17). It returns the other entities.
func (c *Converter) applyRouteAuth(users []routeUser, removed map[routeUser]bool) []routeUser {
	var kept []routeUser
	for _, u := range users {
		route := c.routes[u.ref]
		set := route.Access.AuthStrategies
		if len(set) == 0 {
			kept = append(kept, u)
			continue
		}
		src := issueSource(u.kind, u.name)
		own := c.entityAuthStrategies(u)
		switch {
		case u.kind != kindModel && len(authStrategyKeyList(set)) > 1:
			c.reportError(src.at("config.route.ref"), ConfigFieldInvalid,
				"%s %q uses route %q, which sets more than one auth strategy, and %s supports one",
				u.kind, u.name, u.ref, u.kind)
			removed[u] = true
		case len(*own) > 0 && authStrategyKey(*own) != authStrategyKey(set):
			c.reportError(src.at("access.auth_strategies"), ConfigFieldInvalid,
				"%s %q sets auth strategies that differ from the auth strategies of route %q",
				u.kind, u.name, u.ref)
			removed[u] = true
		default:
			*own = slices.Clone(set)
			kept = append(kept, u)
		}
	}
	return kept
}

// authStrategyKeyList returns refs without duplicates.
func authStrategyKeyList(refs []string) []string {
	return slices.Compact(slices.Sorted(slices.Values(refs)))
}

// tagRouteAuth adds the Route policy tag to the authentication plugins of an
// entity whose Route sets auth strategies. Revert then lifts them to the Route.
func (c *Converter) tagRouteAuth(kind, name string, plugins []kong.Plugin) {
	route := c.routes[c.entityRouteName(kind, name)]
	if route == nil || len(route.Access.AuthStrategies) == 0 {
		return
	}
	for i := range plugins {
		if authPolicyTypes[plugins[i].Name] {
			plugins[i].Tags = append(slices.Clone(plugins[i].Tags), aimap.EncodeRoutePolicy(route.Name))
		}
	}
}

// checkRouteRefs reports the entities with an invalid ref. It returns the others.
func (c *Converter) checkRouteRefs(users []routeUser, removed map[routeUser]bool) []routeUser {
	var kept []routeUser
	for _, u := range users {
		src := issueSource(u.kind, u.name)
		if c.routeRefHasMatchers(u) {
			c.reportError(src.at("config.route"), ConfigFieldInvalid,
				"%s %q sets config.route.ref and also sets fields of the route. Set the fields on route %q.",
				u.kind, u.name, u.ref)
			removed[u] = true
			continue
		}
		if _, ok := c.routes[u.ref]; !ok {
			c.reportError(src.at("config.route.ref"), UndefinedReference,
				"%s %q refers to route %q, which does not exist", u.kind, u.name, u.ref)
			removed[u] = true
			continue
		}
		kept = append(kept, u)
	}
	return kept
}

// routeRefHasMatchers reports whether the route of u sets a field next to ref.
// A model can set config.route.model next to ref.
func (c *Converter) routeRefHasMatchers(u routeUser) bool {
	var node any
	switch u.kind {
	case kindModel:
		rc := c.src.Models[u.index].Config.Route
		rc.Ref, rc.Model = "", aigw.ModelSelectorConfig{}
		node = rc
	case kindMCPServer:
		rc := c.src.MCPServers[u.index].Config.Route
		rc.Ref = ""
		node = rc
	default:
		rc := c.src.Agents[u.index].Config.Route
		rc.Ref = ""
		node = rc
	}
	out, err := yaml.Marshal(node)
	return err != nil || string(out) != "{}\n"
}

// dropDisabledRoutes removes each disabled Route and its entities with no issue.
func (c *Converter) dropDisabledRoutes(users []routeUser, removed map[routeUser]bool) []routeUser {
	disabled := false
	for _, r := range c.src.Routes {
		disabled = disabled || r.Enabled != nil && !*r.Enabled
	}
	if !disabled {
		return users
	}
	var kept []routeUser
	for _, u := range users {
		if r := c.routes[u.ref]; r.Enabled != nil && !*r.Enabled {
			removed[u] = true
			continue
		}
		kept = append(kept, u)
	}
	c.src.Routes = slices.DeleteFunc(slices.Clone(c.src.Routes), func(r aigw.Route) bool {
		return r.Enabled != nil && !*r.Enabled
	})
	c.rebuildRoutes()
	return kept
}

// claimRoutes applies the cardinality rules. The first entity of a Route wins.
func (c *Converter) claimRoutes(users []routeUser, removed map[routeUser]bool) {
	claims := map[string]*routeClaim{}
	for _, u := range users {
		claim := claims[u.ref]
		if c.claimRoute(u, claim) {
			if claim == nil {
				claim = &routeClaim{kind: u.kind, holder: u.name}
				claims[u.ref] = claim
			}
			if u.kind == kindModel {
				claim.models = append(claim.models, &c.src.Models[u.index])
			}
			continue
		}
		removed[u] = true
	}
}

// claimRoute checks u against the earlier entities of its Route. It reports
// an error and returns false when u breaks a rule.
func (c *Converter) claimRoute(u routeUser, claim *routeClaim) bool {
	src := issueSource(u.kind, u.name)
	invalid := func(field, format string, args ...any) bool {
		c.reportError(src.at(field), ConfigFieldInvalid, format, args...)
		return false
	}
	if claim != nil && claim.kind != u.kind {
		return invalid("config.route.ref", "route %q is already used by %s %q, and a route serves one kind of entity",
			u.ref, claim.kind, claim.holder)
	}
	switch u.kind {
	case kindModel:
		return c.claimModelRoute(u, claim, invalid)
	case kindMCPServer:
		if claim != nil {
			return invalid("config.route.ref", "route %q is already used by MCP server %q", u.ref, claim.holder)
		}
		if rc := c.routes[u.ref].Config; len(rc.Hosts) == 0 && len(rc.Paths) == 0 &&
			len(rc.Methods) == 0 && len(rc.Headers) == 0 {
			return invalid("config.route.ref", "route %q has none of hosts, paths, methods, or headers, "+
				"and an MCP server needs one of them", u.ref)
		}
	default:
		if claim != nil {
			return invalid("config.route.ref", "route %q is already used by agent %q", u.ref, claim.holder)
		}
	}
	return true
}

func (c *Converter) claimModelRoute(
	u routeUser, claim *routeClaim, invalid func(field, format string, args ...any) bool,
) bool {
	if claim == nil {
		return true
	}
	m := &c.src.Models[u.index]
	for _, other := range claim.models {
		switch {
		case isPassthrough(m) && isPassthrough(other):
			return invalid("config.route.ref", "route %q is already used by passthrough model %q, "+
				"and a route serves one passthrough model", u.ref, other.Name)
		case isPassthrough(m) != isPassthrough(other):
			return invalid("config.route.ref", "route %q is used by model %q with another format, "+
				"and a passthrough model cannot share a route with a model of another format", u.ref, other.Name)
		}
	}
	first := claim.models[0]
	if authStrategyKey(m.Access.AuthStrategies) != authStrategyKey(first.Access.AuthStrategies) {
		return invalid("access.auth_strategies", "route %q is used by model %q with other auth strategies. "+
			"Models on one route need the same auth strategies.", u.ref, first.Name)
	}
	return true
}

// removeRouteUsers removes the entities of removed from c.src.
func (c *Converter) removeRouteUsers(removed map[routeUser]bool) {
	if len(removed) == 0 {
		return
	}
	drop := map[string]map[int]bool{}
	for u := range removed {
		if drop[u.kind] == nil {
			drop[u.kind] = map[int]bool{}
		}
		drop[u.kind][u.index] = true
	}
	c.src.Models = deleteIndexed(c.src.Models, drop[kindModel])
	c.src.MCPServers = deleteIndexed(c.src.MCPServers, drop[kindMCPServer])
	c.src.Agents = deleteIndexed(c.src.Agents, drop[kindAgent])
}

func deleteIndexed[T any](items []T, drop map[int]bool) []T {
	out := make([]T, 0, len(items))
	for i, item := range items {
		if !drop[i] {
			out = append(out, item)
		}
	}
	return out
}

// applyEffectiveRoutes replaces config.route of each user with a copy of the
// Route config. A model keeps its own selector.
func (c *Converter) applyEffectiveRoutes(users []routeUser) {
	for _, u := range users {
		rc := c.routes[u.ref].Config
		c.entityRoutes[entityRouteKey(u.kind, u.name)] = u.ref
		switch u.kind {
		case kindModel:
			m := &c.src.Models[u.index]
			m.Config.Route = modelRouteFrom(rc, m.Config.Route.Model)
		case kindMCPServer:
			c.src.MCPServers[u.index].Config.Route = effectiveRouteConfig(rc, u.ref)
		default:
			c.src.Agents[u.index].Config.Route = effectiveRouteConfig(rc, u.ref)
		}
	}
}

// effectiveRouteConfig returns a copy of rc named name, with its own slices and maps.
func effectiveRouteConfig(rc aigw.RouteConfig, name string) aigw.RouteConfig {
	rc.Ref = ""
	rc.Name = name
	rc.Paths = cloneStrings(rc.Paths)
	rc.Hosts = cloneStrings(rc.Hosts)
	rc.Methods = cloneStrings(rc.Methods)
	rc.Protocols = cloneStrings(rc.Protocols)
	rc.SNIs = cloneStrings(rc.SNIs)
	rc.Tags = cloneStrings(rc.Tags)
	rc.Headers = cloneHeaders(rc.Headers)
	rc.Sources = slices.Clone(rc.Sources)
	rc.Destinations = slices.Clone(rc.Destinations)
	rc.StripPath = clonePtr(rc.StripPath)
	rc.PreserveHost = clonePtr(rc.PreserveHost)
	rc.HTTPSRedirectStatusCode = clonePtr(rc.HTTPSRedirectStatusCode)
	rc.RegexPriority = clonePtr(rc.RegexPriority)
	rc.RequestBuffering = clonePtr(rc.RequestBuffering)
	rc.ResponseBuffering = clonePtr(rc.ResponseBuffering)
	return rc
}

// modelRouteFrom makes the model route of a Route config. The name stays empty,
// because the converter names the Kong routes of a model.
func modelRouteFrom(rc aigw.RouteConfig, selector aigw.ModelSelectorConfig) aigw.ModelRouteConfig {
	e := effectiveRouteConfig(rc, "")
	return aigw.ModelRouteConfig{
		Paths: e.Paths, Hosts: e.Hosts, Methods: e.Methods, Model: selector,
		Protocols: e.Protocols, Headers: e.Headers, SNIs: e.SNIs,
		Sources: e.Sources, Destinations: e.Destinations,
		StripPath: e.StripPath, PreserveHost: e.PreserveHost,
		HTTPSRedirectStatusCode: e.HTTPSRedirectStatusCode, RegexPriority: e.RegexPriority,
		PathHandling: e.PathHandling, RequestBuffering: e.RequestBuffering,
		ResponseBuffering: e.ResponseBuffering, Tags: e.Tags,
	}
}

func cloneHeaders(in map[string][]string) map[string][]string {
	if in == nil {
		return nil
	}
	out := make(map[string][]string, len(in))
	for k, v := range in {
		out[k] = cloneStrings(v)
	}
	return out
}

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// entityRouteName returns the Route name of an entity with a Route.
func (c *Converter) entityRouteName(kind, name string) string {
	return c.entityRoutes[entityRouteKey(kind, name)]
}

// useRoute gives the Kong route of an MCP server or agent the tag and the
// source of its Route. It fails when another Kong route has the name.
func (c *Converter) useRoute(src ConversionIssueSource, kind, name string, route *kong.Route) error {
	shared := c.entityRouteName(kind, name)
	if shared == "" {
		return nil
	}
	if owner, ok := c.outRouteOwner(route.Name); ok {
		return c.fail(src.at("config.route.ref"), ConfigFieldInvalid,
			"%s %q: route %q makes a Kong route with the name %q, but the Kong route of %s has this name",
			kind, name, shared, route.Name, owner)
	}
	route.Tags = withRouteTag(route.Tags, shared)
	route.Source = source(kindRoute, shared, "config")
	return nil
}

// outRouteOwner returns a description of the owner of the Kong route called
// name in the output.
func (c *Converter) outRouteOwner(name string) (string, bool) {
	owner := func(r kong.Route) string {
		if r.Source == nil {
			return "another entity"
		}
		return fmt.Sprintf("%s %q", r.Source.EntityType, r.Source.EntityName)
	}
	for _, s := range c.out.Services {
		for _, r := range s.Routes {
			if r.Name == name {
				return owner(r), true
			}
		}
	}
	for _, r := range c.out.Routes {
		if r.Name == name {
			return owner(r), true
		}
	}
	return "", false
}
