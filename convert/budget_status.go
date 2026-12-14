package convert

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/Kong/ai-deck-converter/internal/aigw"
	"github.com/Kong/ai-deck-converter/internal/aimap"
	"github.com/Kong/ai-deck-converter/internal/kong"
)

const (
	budgetStatusName      = "budget-status"
	budgetStatusPath      = "/v1/account/budgets"
	budgetStatusWellKnown = "/.well-known/budget-status"
	// budgetStatusServiceURL is a placeholder. The plugin answers and calls no
	// upstream.
	budgetStatusServiceURL         = "http://budget-status.upstream.local"
	budgetStatusWellKnownRouteName = budgetStatusName + "-well-known"

	// budgetStatusHeaderMatch matches a header that has at least one
	// character. An empty header value takes the shared route.
	budgetStatusHeaderMatch = "~*.+"

	// defaultBudgetStatusAuthHeader is the header that an openid-connect
	// strategy reads when it sets no bearer_token_header_name.
	defaultBudgetStatusAuthHeader = "authorization"

	minBudgetStatusTimeout = 100
	maxBudgetStatusTimeout = 5000
)

// budgetStatusAuthGroup is one budget route and the strategies it carries.
// A group holds at most one plugin of each type.
type budgetStatusAuthGroup struct {
	name   string
	header string
	refs   []string
}

// convertBudgetStatus makes the Service and Routes of the budget status
// endpoint. A group of strategies that read the same header shares a Route.
// An openid-connect strategy that reads another header gets a Route that
// matches on that header alone. A strategy that reads no bearer token shares
// the route with no header rule. Each auth plugin falls back to a Consumer that
// the plugin accepts.
func (c *Converter) convertBudgetStatus() {
	b := c.src.BudgetStatus
	if b == nil || b.Exposed == nil || !*b.Exposed {
		return
	}
	src := issueSource(kindBudgetStatus, budgetStatusName)

	c.convertEntity(src, func() error {
		if !c.supports(aimap.FeatureBudgetStatus) {
			// The plugin does not exist below the gate, so the endpoint stays
			// out.
			c.reportUnsupported(src.at("exposed"), Warning, aimap.FeatureBudgetStatus, "budget_status")
			return errSkipEntity
		}
		if err := c.validateBudgetStatusOptions(src, b.Options); err != nil {
			return err
		}
		strategies := c.budgetStatusAuthStrategies()
		groups := c.budgetStatusAuthGroups(strategies)
		if len(groups) == 0 {
			groups = []budgetStatusAuthGroup{{name: budgetStatusName}}
		}
		names := make([]string, 0, len(groups))
		for _, g := range groups {
			names = append(names, g.name)
		}
		if err := c.checkBudgetStatusNames(src, names); err != nil {
			return err
		}
		authPlugins, err := c.scopedAuthStrategyPlugins(src, strategies)
		if err != nil {
			return err
		}
		c.warnBudgetStatusWithoutPrincipals(src, strategies, authPlugins)
		// The fallback Consumer has no request-termination plugin.
		// A request without a credential then reaches the budget status plugin.
		plugins := make(map[string]kong.Plugin, len(strategies))
		for i := range authPlugins {
			authPlugins[i] = withAnonymousFallback(authPlugins[i], aimap.BudgetStatusAnonymousConsumer)
			plugins[strategies[i]] = authPlugins[i]
		}
		if len(authPlugins) > 0 {
			// A Consumer of the user can have plugins that block the request.
			if c.hasConsumer(aimap.BudgetStatusAnonymousConsumer) {
				return c.fail(src.at("exposed"), ConfigFieldInvalid,
					"budget_status makes a Kong consumer with the name %q, but a consumer has this name",
					aimap.BudgetStatusAnonymousConsumer)
			}
			c.ensurePlainConsumer(aimap.BudgetStatusAnonymousConsumer)
		}
		// An empty gateway has no budget to serve, so the 401 is expected.
		if len(authPlugins) == 0 && c.globalAuthPolicy() == nil && c.hasServedModel() {
			c.warn(src.at("exposed"), BehaviorMayDiffer,
				"no converted model has an auth strategy and no global authentication policy exists. "+
					"The budget status endpoint answers 401 to every request.")
		}
		routes := make([]kong.Route, 0, len(groups))
		for _, g := range groups {
			routes = append(routes, c.budgetStatusRoute(src, g, plugins, b.Options))
		}
		c.out.Services = append(c.out.Services, kong.Service{
			Name:   budgetStatusName,
			URL:    budgetStatusServiceURL,
			Routes: routes,
		})
		c.out.Routes = append(c.out.Routes, budgetStatusWellKnownRoute())
		return nil
	})
}

// budgetStatusRoute makes one budget Route for the strategies of g. It keeps
// one plugin of each type, because Kong keeps one plugin of a name per route.
func (c *Converter) budgetStatusRoute(
	src ConversionIssueSource, g budgetStatusAuthGroup, plugins map[string]kong.Plugin,
	options aigw.BudgetStatusOptions,
) kong.Route {
	route := kong.Route{
		Source: source(kindBudgetStatus, budgetStatusName, "exposed"),
		Name:   g.name,
		// The plugin ends the request, so the path matches itself alone.
		Paths: []string{aimap.AnchorPath(budgetStatusPath)},
	}
	if g.header != "" {
		route.Headers = map[string][]string{g.header: {budgetStatusHeaderMatch}}
	}
	kept, collisions := c.budgetStatusKeptRefs(g)
	for _, ref := range kept {
		route.Plugins = append(route.Plugins, plugins[ref])
	}
	for _, collision := range collisions {
		c.warnBudgetStatusCollision(src, collision, g.header)
	}
	route.Plugins = append(route.Plugins, kong.Plugin{
		Name:   aimap.BudgetStatusPlugin,
		Config: budgetStatusPluginConfig(options),
	})
	return route
}

// budgetStatusCollision is a group of strategies of one plugin type that one
// Route cannot all carry.
type budgetStatusCollision struct {
	pluginType string
	// refs holds every strategy of the type, in the order of the models.
	refs []string
	// dropped holds the refs that a route leaves out.
	dropped []string
}

// budgetStatusKeptRefs returns the refs of g that keep a plugin, one per
// plugin type and in the order of the group. It reports each type that a
// later strategy collides with.
func (c *Converter) budgetStatusKeptRefs(g budgetStatusAuthGroup) ([]string, []budgetStatusCollision) {
	var kept, order []string
	refsByType := map[string][]string{}
	for _, ref := range g.refs {
		idp := c.authStrategies[ref]
		if idp == nil {
			continue
		}
		if _, ok := refsByType[idp.Type]; !ok {
			order = append(order, idp.Type)
			kept = append(kept, ref)
		}
		refsByType[idp.Type] = append(refsByType[idp.Type], ref)
	}
	var collisions []budgetStatusCollision
	for _, pluginType := range order {
		refs := refsByType[pluginType]
		if len(refs) == 1 {
			continue
		}
		collisions = append(collisions, budgetStatusCollision{
			pluginType: pluginType,
			refs:       refs,
			dropped:    refs[1:],
		})
	}
	return kept, collisions
}

// warnBudgetStatusCollision reports the strategies that a budget Route cannot
// keep. Kong keeps one plugin of a name per route, so the later strategies
// are left out.
func (c *Converter) warnBudgetStatusCollision(
	src ConversionIssueSource, collision budgetStatusCollision, header string,
) {
	refs := quotedNames(collision.refs)
	dropped := quotedNames(collision.dropped)
	if collision.pluginType == authStrategyTypeOpenIDConnect {
		if header == "" {
			// One strategy may read no bearer token, so its header name would
			// be wrong here.
			c.warn(src.at("exposed"), RoutingConflict,
				"auth strategies %s share the budget status route, which has no header rule. "+
					"The route keeps the first strategy only. "+
					"Kong keeps one openid-connect plugin per route, so the callers of %s are refused.",
				refs, dropped)
			return
		}
		c.warn(src.at("exposed"), RoutingConflict,
			"auth strategies %s read the token from the %s header. "+
				"The budget status route keeps the first strategy only. "+
				"Kong keeps one openid-connect plugin per route, so the callers of %s are refused.",
			refs, header, dropped)
		return
	}
	c.warn(src.at("exposed"), RoutingConflict,
		"auth strategies %s use %s on the budget status route. "+
			"The budget status route keeps the first strategy only, so the callers of %s are refused.",
		refs, collision.pluginType, dropped)
}

// quotedNames quotes each name and joins them as "a", "b" and "c".
func quotedNames(names []string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = fmt.Sprintf("%q", name)
	}
	switch len(quoted) {
	case 0:
		return ""
	case 1:
		return quoted[0]
	}
	return strings.Join(quoted[:len(quoted)-1], ", ") + " and " + quoted[len(quoted)-1]
}

// budgetStatusAuthGroups groups the strategies of refs by the header that an
// openid-connect strategy reads. A key-auth strategy and a strategy that reads
// no bearer token share the route with no header rule. The group order follows
// refs.
func (c *Converter) budgetStatusAuthGroups(refs []string) []budgetStatusAuthGroup {
	var groups []budgetStatusAuthGroup
	index := map[string]int{}
	// The well-known route keeps its name. The shared group takes the budget
	// status name.
	used := map[string]bool{budgetStatusWellKnownRouteName: true}
	for _, ref := range refs {
		header := c.budgetStatusAuthHeader(ref)
		i, ok := index[header]
		if !ok {
			i = len(groups)
			index[header] = i
			groups = append(groups, budgetStatusAuthGroup{
				name:   uniqueBudgetStatusRouteName(budgetStatusRouteName(header), used),
				header: header,
			})
		}
		groups[i].refs = append(groups[i].refs, ref)
	}
	return groups
}

// bearerTokenAuthMethods are the openid-connect auth methods that read the
// bearer token header. The plugin reads the header for each of them.
var bearerTokenAuthMethods = map[string]bool{
	"bearer":        true,
	"introspection": true,
	"userinfo":      true,
	"kong_oauth2":   true,
}

// budgetStatusAuthHeader returns the header that an openid-connect strategy
// reads the token from. It returns "" for a key-auth strategy, for a strategy
// that reads no bearer token, and for a strategy that reads the default
// Authorization header.
func (c *Converter) budgetStatusAuthHeader(ref string) string {
	idp := c.authStrategies[ref]
	if idp == nil || idp.Type != authStrategyTypeOpenIDConnect {
		return ""
	}
	// An empty list means every method, and the default list reads the header.
	if methods := aimap.ConfigStrings(idp.Config, "auth_methods"); len(methods) > 0 &&
		!slices.ContainsFunc(methods, func(method string) bool { return bearerTokenAuthMethods[method] }) {
		return ""
	}
	name, _ := idp.Config["bearer_token_header_name"].(string)
	header, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(name)), ":")
	if header == "" || header == defaultBudgetStatusAuthHeader {
		return ""
	}
	return header
}

// budgetStatusRouteName returns the Route name of a group. The shared group
// keeps the budget status name.
func budgetStatusRouteName(header string) string {
	if header == "" {
		return budgetStatusName
	}
	name := strings.Trim(listNameUnsafe.ReplaceAllString(header, "-"), "-")
	if name == "" {
		name = "header"
	}
	return budgetStatusName + "-" + name
}

// uniqueBudgetStatusRouteName returns base, or base with a counter, and
// records the name as used.
func uniqueBudgetStatusRouteName(base string, used map[string]bool) string {
	name := base
	for i := 2; used[name]; i++ {
		name = fmt.Sprintf("%s-%d", base, i)
	}
	used[name] = true
	return name
}

// checkBudgetStatusNames fails when an entity of the output already has the
// name of the budget status Service or of one of its Routes. Two entities of
// one name get one ID in db-less mode.
func (c *Converter) checkBudgetStatusNames(src ConversionIssueSource, routeNames []string) error {
	for _, svc := range c.out.Services {
		if svc.Name == budgetStatusName {
			return c.fail(src.at("exposed"), ConfigFieldInvalid,
				"budget_status makes a Kong service with the name %q, but the Kong service of %s has this name",
				budgetStatusName, serviceOwner(svc))
		}
	}
	names := make([]string, 0, len(routeNames)+1)
	names = append(names, budgetStatusWellKnownRouteName)
	names = append(names, routeNames...)
	for _, name := range names {
		if owner, ok := c.outRouteOwner(name); ok {
			return c.fail(src.at("exposed"), ConfigFieldInvalid,
				"budget_status makes a Kong route with the name %q, but the Kong route of %s has this name",
				name, owner)
		}
	}
	return nil
}

func serviceOwner(svc kong.Service) string {
	if svc.Source == nil {
		return "another entity"
	}
	return fmt.Sprintf("%s %q", svc.Source.EntityType, svc.Source.EntityName)
}

// warnBudgetStatusWithoutPrincipals warns for each auth strategy and global
// authentication policy on the Route that does not enable principals. The
// plugin answers 403 to a caller without a Kong Identity principal.
func (c *Converter) warnBudgetStatusWithoutPrincipals(
	src ConversionIssueSource, refs []string, authPlugins []kong.Plugin,
) {
	const consequence = "The budget status endpoint answers 403 to the callers that it authenticates."
	for _, ref := range refs {
		if idp := c.authStrategies[ref]; !principalsEnabled(idp.Config) {
			c.warn(src.at("exposed"), BehaviorMayDiffer,
				"auth strategy %q does not set config.principals.enabled to true. "+consequence, ref)
		}
	}
	p := c.globalAuthPolicy()
	if p == nil || principalsEnabled(p.Config) {
		return
	}
	// A Route plugin of the same name replaces the global plugin.
	if slices.ContainsFunc(authPlugins, func(a kong.Plugin) bool { return a.Name == p.Type }) {
		return
	}
	c.warn(src.at("exposed"), BehaviorMayDiffer,
		"global authentication policy %q does not set config.principals.enabled to true. "+consequence, p.Name)
}

// budgetStatusAuthStrategies returns the auth strategy names of the enabled
// models that converted, without duplicates and in model order.
func (c *Converter) budgetStatusAuthStrategies() []string {
	var refs []string
	for i := range c.src.Models {
		if !c.servedModel(i) {
			continue
		}
		for _, ref := range c.src.Models[i].Access.AuthStrategies {
			if !slices.Contains(refs, ref) {
				refs = append(refs, ref)
			}
		}
	}
	return refs
}

// servedModel reports whether the model at index i makes output.
func (c *Converter) servedModel(i int) bool {
	if _, skipped := c.skippedModels[i]; skipped {
		return false
	}
	return !isDisabled(&c.src.Models[i])
}

// hasServedModel reports whether at least one model makes output.
func (c *Converter) hasServedModel() bool {
	for i := range c.src.Models {
		if c.servedModel(i) {
			return true
		}
	}
	return false
}

// budgetStatusWellKnownRoute redirects the well-known path to the endpoint.
// It has no auth plugins, so every client can find the endpoint.
func budgetStatusWellKnownRoute() kong.Route {
	return kong.Route{
		Source:  source(kindBudgetStatus, budgetStatusName, "exposed"),
		Name:    budgetStatusWellKnownRouteName,
		Paths:   []string{aimap.AnchorPath(budgetStatusWellKnown)},
		Methods: []string{"GET"},
		Plugins: []kong.Plugin{
			{
				Name:   "request-termination",
				Config: map[string]any{"status_code": http.StatusTemporaryRedirect},
			},
			{
				Name: "response-transformer",
				Config: map[string]any{
					"add": map[string]any{"headers": []any{"Location:" + budgetStatusPath}},
				},
			},
		},
	}
}

func budgetStatusPluginConfig(o aigw.BudgetStatusOptions) map[string]any {
	if o.Timeout == nil {
		return nil
	}
	return map[string]any{"timeout": *o.Timeout}
}

// validateBudgetStatusOptions applies the checks of the budget_status plugin
// schema. The data plane rejects the whole configuration when one fails.
func (c *Converter) validateBudgetStatusOptions(src ConversionIssueSource, o aigw.BudgetStatusOptions) error {
	if t := o.Timeout; t != nil && (*t < minBudgetStatusTimeout || *t > maxBudgetStatusTimeout) {
		return c.fail(src.at("options.timeout"), ConfigFieldInvalid,
			"options.timeout %d must be between %d and %d", *t, minBudgetStatusTimeout, maxBudgetStatusTimeout)
	}
	return nil
}
