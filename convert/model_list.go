package convert

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/Kong/ai-deck-converter/internal/aigw"
	"github.com/Kong/ai-deck-converter/internal/aimap"
	"github.com/Kong/ai-deck-converter/internal/kong"
)

// modelListRoute holds the list entries that share one list route.
type modelListRoute struct {
	path        string
	base        string
	formats     []string
	rules       aigw.ModelRouteConfig
	entityRoute string
	authPlugins []kong.Plugin
	models      []string
	entries     []modelListEntry
}

// modelListEntry is one alias of a model on a list.
type modelListEntry struct {
	model     *aigw.Model
	alias     string
	format    string
	providers []string
}

// modelListHit is one listable route of a model, found during the model pass.
type modelListHit struct {
	base     string
	format   string
	provider string
}

// listRouteRules keeps the route fields that decide which requests a list
// route matches. The list route has its own paths and methods.
func listRouteRules(rc aigw.ModelRouteConfig) aigw.ModelRouteConfig {
	return aigw.ModelRouteConfig{
		Hosts:        rc.Hosts,
		Headers:      rc.Headers,
		SNIs:         rc.SNIs,
		Sources:      rc.Sources,
		Destinations: rc.Destinations,
		Protocols:    rc.Protocols,
	}
}

// isListedModel reports whether m stays on its lists.
func isListedModel(m *aigw.Model) bool {
	return m.Config.Model.Listed == nil || *m.Config.Model.Listed
}

// addModelListHits adds the aliases of m to the list routes of the pass.
func (c *Converter) addModelListHits(
	st *modelPass, m *aigw.Model, aliases []string, hits []modelListHit, authPlugins []kong.Plugin,
) error {
	if !isListedModel(m) || len(hits) == 0 {
		return nil
	}
	aliases = c.listableAliases(m, aliases)
	if len(aliases) == 0 {
		return nil
	}
	rules := listRouteRules(m.Config.Route)
	rulesKey, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	entityRoute := c.entityRouteName(kindModel, m.Name)
	for _, hit := range hits {
		path := aimap.ModelListPath(hit.base, hit.format)
		key := path + "|" + string(rulesKey) + "|" + authStrategyKey(m.Access.AuthStrategies) +
			"|" + entityRoute
		lr := st.listRoutes[key]
		if lr == nil {
			lr = &modelListRoute{
				path:        path,
				base:        hit.base,
				rules:       rules,
				entityRoute: entityRoute,
				authPlugins: authPlugins,
			}
			st.listRoutes[key] = lr
			st.listOrder = append(st.listOrder, key)
		}
		if !slices.Contains(lr.formats, hit.format) {
			lr.formats = append(lr.formats, hit.format)
		}
		if !slices.Contains(lr.models, m.Name) {
			lr.models = append(lr.models, m.Name)
		}
		for _, alias := range aliases {
			lr.addEntry(m, alias, hit.format, hit.provider)
		}
	}
	return nil
}

// listableAliases returns the aliases that a list can carry. It warns for each
// blank alias of config.route.model.values that it leaves out.
func (c *Converter) listableAliases(m *aigw.Model, aliases []string) []string {
	values := m.Config.Route.Model.Values
	out := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		if listableAlias(alias) {
			out = append(out, alias)
			continue
		}
		index := slices.Index(values, alias)
		if index < 0 {
			continue
		}
		c.warn(issueSource(kindModel, m.Name).at(fmt.Sprintf("config.route.model.values[%d]", index)),
			ConfigFieldDropped,
			"model %q: the alias in config.route.model.values[%d] is blank. "+
				"The model list leaves it out, because ai-models-list rejects a blank entry name.",
			m.Name, index)
	}
	return out
}

// listableAlias reports whether an ai-models-list entry accepts the alias.
// The plugin requires one character that is not whitespace in the name.
func listableAlias(alias string) bool {
	return strings.TrimLeft(alias, " \t\n\v\f\r") != ""
}

func (lr *modelListRoute) addEntry(m *aigw.Model, alias, format, provider string) {
	for i := range lr.entries {
		e := &lr.entries[i]
		if e.model == m && e.alias == alias && e.format == format {
			if !slices.Contains(e.providers, provider) {
				e.providers = append(e.providers, provider)
			}
			return
		}
	}
	lr.entries = append(lr.entries, modelListEntry{
		model: m, alias: alias, format: format, providers: []string{provider},
	})
}

// convertModelLists adds a list route for each group of listed models. It
// runs after the agents. An agent route can own a list path.
func (c *Converter) convertModelLists() {
	if !c.supports(aimap.FeatureModelLists) || len(c.modelListRoutes) == 0 {
		return
	}
	service := c.gatewayService()
	if service == nil {
		return
	}
	used := c.usedRouteNames()
	warned := map[*aigw.Model]bool{}
	for _, lr := range c.modelListRoutes {
		if c.entityOwnsListPath(lr) {
			continue
		}
		for _, e := range lr.entries {
			if !warned[e.model] && readsRequestContext(e.model.Access.ACLs) {
				warned[e.model] = true
				c.warn(issueSource(kindModel, e.model.Name).at("access.acls"), BehaviorMayDiffer,
					"model %q: an access rule reads the request. The model list cannot check it, "+
						"so the list shows the model to every caller. "+
						"Set config.model.listed to false to hide the model.",
					e.model.Name)
			}
		}
		route, plugins := c.modelListKongRoute(lr, used)
		c.modelRouteModels[route.Name] = lr.models
		service.Routes = append(service.Routes, route)
		c.out.Plugins = append(c.out.Plugins, plugins...)
	}
}

func (c *Converter) modelListKongRoute(lr *modelListRoute, used map[string]bool) (kong.Route, []kong.Plugin) {
	format := lr.formats[0]
	if slices.Contains(lr.formats, "openai") {
		format = "openai"
	}
	name := format + "-models"
	if lr.entityRoute == "" {
		if base := listBaseName(lr.base); base != "" {
			name += "-" + base
		}
	}
	name = uniqueModelRouteName(routePrefix(lr.entityRoute)+name, used)

	fallback := needsAnonymousFallback(lr.authPlugins)
	var plugins []kong.Plugin
	for _, p := range lr.authPlugins {
		if !fallback {
			p = withoutAnonymousFallback(p)
		}
		p.Route = kong.NewStringRef(name)
		plugins = append(plugins, p)
	}
	plugins = append(plugins, kong.Plugin{
		Name:   aimap.ModelListPlugin,
		Route:  kong.NewStringRef(name),
		Config: map[string]any{"models": lr.pluginEntries()},
		Source: source(kindModel, lr.models[0], "access.acls"),
	})

	return kong.Route{
		Source:       c.modelRouteSource(lr.models[0], lr.entityRoute),
		Name:         name,
		Paths:        []string{lr.path},
		Methods:      []string{"GET", "OPTIONS"},
		Protocols:    aimap.RouteProtocols(lr.rules.Protocols, false),
		Hosts:        lr.rules.Hosts,
		Headers:      lr.rules.Headers,
		SNIs:         cloneStrings(lr.rules.SNIs),
		Sources:      toKongCIDRPorts(lr.rules.Sources),
		Destinations: toKongCIDRPorts(lr.rules.Destinations),
		StripPath:    new(false),
		Tags:         withRouteTag(nil, lr.entityRoute),
	}, plugins
}

func (lr *modelListRoute) pluginEntries() []map[string]any {
	entries := make([]map[string]any, 0, len(lr.entries))
	for _, e := range lr.entries {
		entry := map[string]any{
			"name":      e.alias,
			"format":    e.format,
			"providers": slices.Clone(e.providers),
		}
		if access := aclConfig(e.model.Access.ACLs); access != nil {
			entry["access"] = access
		}
		entries = append(entries, entry)
	}
	return entries
}

var listNameUnsafe = regexp.MustCompile(`[^A-Za-z0-9]+`)

// listBaseName returns the base path as a part of a Kong name. The root has
// no part.
func listBaseName(base string) string {
	base = strings.TrimPrefix(base, "~")
	return strings.Trim(listNameUnsafe.ReplaceAllString(base, "-"), "-")
}

// readsRequestContext reports whether a CEL rule of acls reads the request.
func readsRequestContext(acls aigw.ACLs) bool {
	return slices.ContainsFunc(slices.Concat(acls.AllowWhen, acls.DenyWhen), aimap.ReadsRequestContext)
}

// gatewayService returns the Service of the model routes.
func (c *Converter) gatewayService() *kong.Service {
	for i := range c.out.Services {
		if c.out.Services[i].Name == aimap.GatewayServiceName {
			return &c.out.Services[i]
		}
	}
	return nil
}

func (c *Converter) usedRouteNames() map[string]bool {
	used := map[string]bool{}
	for _, svc := range c.out.Services {
		for _, r := range svc.Routes {
			used[r.Name] = true
		}
	}
	for _, r := range c.out.Routes {
		used[r.Name] = true
	}
	return used
}

// sharedRouteOwners returns the owner of each Route that an agent or MCP
// server uses. An entity route with a Route ref has the Route as its source.
func (c *Converter) sharedRouteOwners() map[string]ConversionIssueSource {
	owners := map[string]ConversionIssueSource{}
	for i := range c.src.Agents {
		if route := c.entityRouteName(kindAgent, c.src.Agents[i].Name); route != "" {
			owners[route] = issueSource(kindAgent, c.src.Agents[i].Name)
		}
	}
	for i := range c.src.MCPServers {
		if route := c.entityRouteName(kindMCPServer, c.src.MCPServers[i].Name); route != "" {
			owners[route] = issueSource(kindMCPServer, c.src.MCPServers[i].Name)
		}
	}
	return owners
}

// listPathOwner returns the entity that owns the output route when it can take
// the list path. A route of a shared Route has the Route as its source.
func listPathOwner(shared map[string]ConversionIssueSource, r kong.Route) (ConversionIssueSource, bool) {
	if r.Source == nil {
		return ConversionIssueSource{}, false
	}
	switch r.Source.EntityType {
	case kindAgent, kindMCPServer:
		return issueSource(r.Source.EntityType, r.Source.EntityName), true
	case kindRoute:
		owner, ok := shared[r.Source.EntityName]
		return owner, ok
	}
	return ConversionIssueSource{}, false
}

// entityOwnsListPath reports whether an enabled agent or MCP server route
// answers GET on the list path. The entity keeps the path and gets a warning.
func (c *Converter) entityOwnsListPath(lr *modelListRoute) bool {
	list := kong.Route{
		Methods:      []string{"GET"},
		Protocols:    aimap.RouteProtocols(lr.rules.Protocols, false),
		Hosts:        lr.rules.Hosts,
		Headers:      lr.rules.Headers,
		SNIs:         lr.rules.SNIs,
		Sources:      toKongCIDRPorts(lr.rules.Sources),
		Destinations: toKongCIDRPorts(lr.rules.Destinations),
	}
	listPath := plainListPath(lr.path)
	shared := c.sharedRouteOwners()
	for _, svc := range c.out.Services {
		if svc.Enabled != nil && !*svc.Enabled {
			continue
		}
		for _, r := range svc.Routes {
			owner, ok := listPathOwner(shared, r)
			if !ok {
				continue
			}
			if !agentCoversPath(r.Paths, listPath) {
				continue
			}
			agent := r
			agent.Paths = nil
			if !routesOverlap(agent, list) {
				continue
			}
			full := list
			full.Methods = []string{"GET", "OPTIONS"}
			full.Paths = []string{listPath}
			agent.Paths = []string{listPath}
			if refines(agent, full) {
				continue
			}
			c.warn(owner.at("config.route"), RoutingConflict,
				"%s %q answers GET on %s, so the converter makes no model list there. "+
					"Set config.model.listed to false on the models of that path to clear this warning.",
				owner.Kind, owner.Name, listPath)
			return true
		}
	}
	return false
}

// plainListPath returns the path that an anchored list path matches.
func plainListPath(path string) string {
	if p, ok := strings.CutPrefix(path, "~"); ok {
		p = strings.TrimSuffix(p, "/?$")
		if unquoted, ok := unquoteRegex(p); ok {
			return unquoted
		}
		return path
	}
	return path
}

// unquoteRegex reverses regexp.QuoteMeta. It fails on a real regex.
func unquoteRegex(s string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '\\' && i+1 < len(s) {
			i++
			b.WriteByte(s[i])
			continue
		}
		if strings.ContainsRune(`.+*?()|[]{}^$`, rune(ch)) {
			return "", false
		}
		b.WriteByte(ch)
	}
	return b.String(), true
}

// agentCoversPath reports whether agent paths can match listPath. No paths
// match every path. A pattern list path is covered by the same pattern or by
// a plain path at or above its literal prefix.
func agentCoversPath(paths []string, listPath string) bool {
	if len(paths) == 0 {
		return true
	}
	if pattern, ok := strings.CutPrefix(listPath, "~"); ok {
		return agentCoversPattern(pattern, paths)
	}
	for _, p := range paths {
		if regex, ok := strings.CutPrefix(p, "~"); ok {
			if regexMatchesPath(regex, listPath) {
				return true
			}
			continue
		}
		// The list path matches its own trailing slash.
		if p == listPath+"/" || strings.HasPrefix(listPath, p) {
			return true
		}
	}
	return false
}

// agentCoversPattern reports whether agent paths can match the pattern of a
// pattern list path. A different pattern is undecidable, so it does not cover.
func agentCoversPattern(pattern string, paths []string) bool {
	prefix := regexLiteralPrefix(pattern)
	for _, p := range paths {
		if p == "~"+pattern {
			return true
		}
		if strings.HasPrefix(p, "~") {
			continue
		}
		if prefix == "" || strings.HasPrefix(prefix, p) || regexMatchesPath(pattern, p) {
			return true
		}
	}
	return false
}

// regexLiteralPrefix returns the literal part of pattern before its first
// metacharacter. A leading start anchor is not part of that part.
func regexLiteralPrefix(pattern string) string {
	var b strings.Builder
	for i := 0; i < len(pattern); i++ {
		ch := pattern[i]
		switch ch {
		case '^':
			if i == 0 {
				continue
			}
			return b.String()
		case '\\':
			if i+1 == len(pattern) {
				return b.String()
			}
			i++
			if isAlnumByte(pattern[i]) {
				return b.String()
			}
			b.WriteByte(pattern[i])
		case '.', '+', '*', '?', '(', ')', '[', ']', '{', '}', '$', '|':
			return b.String()
		default:
			b.WriteByte(ch)
		}
	}
	return b.String()
}

func isAlnumByte(ch byte) bool {
	return ch >= '0' && ch <= '9' || ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z'
}

// regexMatchesPath reports whether a Kong regex path can match path or
// path with a trailing slash. Kong anchors a regex path at the start.
func regexMatchesPath(regex, path string) bool {
	re, err := regexp.Compile("^(?:" + regex + ")")
	if err != nil {
		return true
	}
	return re.MatchString(path) || re.MatchString(path+"/")
}

// warnUnsupportedListed reports config.model.listed below the gate.
func (c *Converter) warnUnsupportedListed(src ConversionIssueSource, m *aigw.Model) {
	if m.Config.Model.Listed != nil && !c.supports(aimap.FeatureModelLists) {
		c.reportUnsupported(src.at("config.model.listed"), Warning, aimap.FeatureModelLists,
			"config.model.listed")
	}
}
