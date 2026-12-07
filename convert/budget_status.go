package convert

import (
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/Kong/ai-deck-converter/internal/aigw"
	"github.com/Kong/ai-deck-converter/internal/aimap"
	"github.com/Kong/ai-deck-converter/internal/kong"
)

const (
	budgetStatusName      = "budget-status"
	budgetStatusWellKnown = "/.well-known/budget-status"

	minBudgetStatusTimeout = 100
	maxBudgetStatusTimeout = 10000
)

var budgetResourceURLPattern = regexp.MustCompile(`^https?://[^/\s]+`)

// convertBudgetStatus makes the Route of the budget status endpoint. The Route
// has no Service. It authenticates with every auth strategy of a converted
// model, because the endpoint answers 401 without a credential.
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
			Paths: []string{aimap.AnchorPath(budgetStatusRoutePath(resource))},
			Plugins: append(authPlugins, kong.Plugin{
				Name:   aimap.BudgetStatusPlugin,
				Config: budgetStatusPluginConfig(b.Options, resource),
			}),
		}
		// The data plane redirects the well-known path only when the Route
		// matches it.
		if b.Options.Resource != "" {
			route.Paths = append(route.Paths, aimap.AnchorPath(budgetStatusWellKnown))
		}
		c.out.Routes = append(c.out.Routes, route)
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

// budgetStatusRoutePath returns the path part of a valid resource. A URL
// without a path gives "/".
func budgetStatusRoutePath(resource string) string {
	if strings.HasPrefix(resource, "/") {
		return resource
	}
	u, err := url.Parse(resource)
	if err != nil || u.Path == "" {
		return "/"
	}
	return u.Path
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
	if r := o.Resource; r != "" && !strings.HasPrefix(r, "/") && !budgetResourceURLPattern.MatchString(r) {
		return c.fail(src.at("options.resource"), ConfigFieldInvalid,
			`options.resource %q must start with "/" or be an http or https URL`, r)
	}
	return nil
}
