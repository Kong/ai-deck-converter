package convert

import (
	"net/http"
	"slices"
	"strings"

	"github.com/Kong/ai-deck-converter/internal/aigw"
	"github.com/Kong/ai-deck-converter/internal/aimap"
	"github.com/Kong/ai-deck-converter/internal/kong"
)

const (
	budgetStatusName      = "budget-status"
	budgetStatusWellKnown = "/.well-known/budget-status"
	// budgetStatusServiceURL is a placeholder. The plugin answers and calls no
	// upstream.
	budgetStatusServiceURL         = "http://budget-status.upstream.local"
	budgetStatusWellKnownRouteName = budgetStatusName + "-well-known"

	minBudgetStatusTimeout = 100
	maxBudgetStatusTimeout = 10000
)

// convertBudgetStatus makes the Service and Routes of the budget status
// endpoint. The endpoint Route uses every auth strategy of a converted model.
// Each auth plugin falls back to a Consumer that the plugin accepts.
func (c *Converter) convertBudgetStatus() {
	b := c.src.BudgetStatus
	if b == nil || b.Enabled == nil || !*b.Enabled {
		return
	}
	src := issueSource(kindBudgetStatus, budgetStatusName)

	c.convertEntity(src, func() error {
		if !c.supports(aimap.FeatureBudgetStatus) {
			// The plugin does not exist below the gate, so the endpoint stays
			// out.
			c.reportUnsupported(src.at("enabled"), Warning, aimap.FeatureBudgetStatus, "budget_status")
			return errSkipEntity
		}
		if err := c.validateBudgetStatusOptions(src, b.Options); err != nil {
			return err
		}
		resource := b.Options.Resource
		if resource == "" {
			resource = aimap.BudgetStatusDefaultResource
		}
		authPlugins, err := c.scopedAuthStrategyPlugins(src, c.budgetStatusAuthStrategies())
		if err != nil {
			return err
		}
		// The fallback Consumer has no request-termination plugin.
		// A request without a credential then reaches the budget status plugin.
		for i := range authPlugins {
			authPlugins[i] = withAnonymousFallback(authPlugins[i], aimap.BudgetStatusAnonymousConsumer)
		}
		if len(authPlugins) > 0 {
			c.ensurePlainConsumer(aimap.BudgetStatusAnonymousConsumer)
		}
		if len(authPlugins) == 0 && c.globalAuthPolicy() == nil {
			c.warn(src.at("enabled"), BehaviorMayDiffer,
				"no converted model has an auth strategy and no global authentication policy exists. "+
					"The budget status endpoint answers 401 to every request.")
		}
		// The plugin ends the request, so the path matches itself alone.
		route := kong.Route{
			Name:  budgetStatusName,
			Paths: []string{aimap.AnchorPath(resource)},
			Plugins: append(authPlugins, kong.Plugin{
				Name:   aimap.BudgetStatusPlugin,
				Config: budgetStatusPluginConfig(b.Options, resource),
			}),
		}
		c.out.Services = append(c.out.Services, kong.Service{
			Name:   budgetStatusName,
			URL:    budgetStatusServiceURL,
			Routes: []kong.Route{route},
		})
		c.out.Routes = append(c.out.Routes, budgetStatusWellKnownRoute(resource))
		return nil
	})
}

// budgetStatusAuthStrategies returns the auth strategy names of the enabled
// models that converted, without duplicates and in model order.
func (c *Converter) budgetStatusAuthStrategies() []string {
	var refs []string
	for i := range c.src.Models {
		m := &c.src.Models[i]
		if _, skipped := c.skippedModels[i]; skipped || isDisabled(m) {
			continue
		}
		for _, ref := range m.Access.AuthStrategies {
			if !slices.Contains(refs, ref) {
				refs = append(refs, ref)
			}
		}
	}
	return refs
}

// budgetStatusWellKnownRoute redirects the well-known path to the resource.
// It has no auth plugins, so every client can find the endpoint.
func budgetStatusWellKnownRoute(resource string) kong.Route {
	return kong.Route{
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
					"add": map[string]any{"headers": []any{"Location:" + resource}},
				},
			},
		},
	}
}

func budgetStatusPluginConfig(o aigw.BudgetStatusOptions, resource string) map[string]any {
	cfg := map[string]any{
		"resource": resource,
	}
	if o.Timeout != nil {
		cfg["timeout"] = *o.Timeout
	}
	return cfg
}

// validateBudgetStatusOptions applies the checks of the budget_status plugin
// schema. The data plane rejects the whole configuration when one fails.
func (c *Converter) validateBudgetStatusOptions(src ConversionIssueSource, o aigw.BudgetStatusOptions) error {
	if t := o.Timeout; t != nil && (*t < minBudgetStatusTimeout || *t > maxBudgetStatusTimeout) {
		return c.fail(src.at("options.timeout"), ConfigFieldInvalid,
			"options.timeout %d must be between %d and %d", *t, minBudgetStatusTimeout, maxBudgetStatusTimeout)
	}
	if r := o.Resource; r != "" && !strings.HasPrefix(r, "/") {
		return c.fail(src.at("options.resource"), ConfigFieldInvalid,
			`options.resource %q must be a path that starts with "/"`, r)
	}
	return nil
}
