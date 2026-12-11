package convert

import (
	"fmt"
	"net/http"
	"slices"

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

	minBudgetStatusTimeout = 100
	maxBudgetStatusTimeout = 5000
)

// convertBudgetStatus makes the Service and Routes of the budget status
// endpoint. The endpoint Route uses every auth strategy of a converted model.
// Each auth plugin falls back to a Consumer that the plugin accepts.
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
		if err := c.checkBudgetStatusNames(src); err != nil {
			return err
		}
		refs := c.budgetStatusAuthStrategies()
		authPlugins, err := c.scopedAuthStrategyPlugins(src, refs)
		if err != nil {
			return err
		}
		c.warnBudgetStatusWithoutPrincipals(src, refs, authPlugins)
		// The fallback Consumer has no request-termination plugin.
		// A request without a credential then reaches the budget status plugin.
		for i := range authPlugins {
			authPlugins[i] = withAnonymousFallback(authPlugins[i], aimap.BudgetStatusAnonymousConsumer)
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
		// The plugin ends the request, so the path matches itself alone.
		route := kong.Route{
			Source: source(kindBudgetStatus, budgetStatusName, "exposed"),
			Name:   budgetStatusName,
			Paths:  []string{aimap.AnchorPath(budgetStatusPath)},
			Plugins: append(authPlugins, kong.Plugin{
				Name:   aimap.BudgetStatusPlugin,
				Config: budgetStatusPluginConfig(b.Options),
			}),
		}
		c.out.Services = append(c.out.Services, kong.Service{
			Name:   budgetStatusName,
			URL:    budgetStatusServiceURL,
			Routes: []kong.Route{route},
		})
		c.out.Routes = append(c.out.Routes, budgetStatusWellKnownRoute())
		return nil
	})
}

// checkBudgetStatusNames fails when an entity of the output already has the
// name of the budget status Service or of one of its Routes. Two entities of
// one name get one ID in db-less mode.
func (c *Converter) checkBudgetStatusNames(src ConversionIssueSource) error {
	for _, svc := range c.out.Services {
		if svc.Name == budgetStatusName {
			return c.fail(src.at("exposed"), ConfigFieldInvalid,
				"budget_status makes a Kong service with the name %q, but the Kong service of %s has this name",
				budgetStatusName, serviceOwner(svc))
		}
	}
	for _, name := range []string{budgetStatusName, budgetStatusWellKnownRouteName} {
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
