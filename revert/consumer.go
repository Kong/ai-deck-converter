package revert

import (
	"github.com/Kong/ai-deck-converter/internal/aigw"
	"github.com/Kong/ai-deck-converter/internal/aimap"
	"github.com/Kong/ai-deck-converter/internal/kong"
)

// anonymousConsumerName mirrors convert.anonymousConsumerName: the
// username/custom_id of the synthesized anonymous-fallback Consumer.
const anonymousConsumerName = "anonymous"

const unauthorizedStatusCode = 401

func (r *Reverter) revertConsumerGroups() error {
	for i := range r.src.ConsumerGroups {
		g := &r.src.ConsumerGroups[i]
		plugins := append(append([]kong.Plugin{}, g.Plugins...), r.idx.group[g.Name]...)
		refs, acls := r.policyRefs(plugins)
		if !acls.IsEmpty() {
			if err := r.warn("acl plugin on consumer group %q has no AI Gateway representation; dropped", g.Name); err != nil {
				return err
			}
		}
		r.out.ConsumerGroups = append(r.out.ConsumerGroups, aigw.ConsumerGroup{
			Name:     g.Name,
			Policies: refs,
			Labels:   r.tagsToLabels(g.Tags),
		})
	}
	return nil
}

func (r *Reverter) revertConsumers() error {
	for i := range r.src.Consumers {
		c := &r.src.Consumers[i]
		name := c.Username
		if name == "" {
			name = c.CustomID
		}
		if isSynthesizedAnonymousConsumer(c) || isBudgetStatusAnonymousConsumer(c) && r.hasBudgetStatusRoute() {
			// Converter-generated auth-strategy infrastructure, not
			// user-declared state; recreated automatically on the next convert.
			continue
		}
		plugins := append(append([]kong.Plugin{}, c.Plugins...), r.idx.consumer[c.Username]...)
		refs, acls := r.policyRefs(plugins)
		if !acls.IsEmpty() {
			if err := r.warn("acl plugin on consumer %q has no AI Gateway representation; dropped", name); err != nil {
				return err
			}
		}
		groups := make([]string, len(c.Groups))
		for j, g := range c.Groups {
			groups[j] = g.Name
		}
		ac := aigw.Consumer{
			Name:           name,
			CustomID:       c.CustomID,
			ConsumerGroups: groups,
			Policies:       refs,
			Labels:         r.tagsToLabels(c.Tags),
		}
		for j := range c.KeyAuthCredentials {
			cred := &c.KeyAuthCredentials[j]
			ac.Credentials = append(ac.Credentials, aigw.Credential{
				Type:   "api-key",
				APIKey: cred.Key,
				TTL:    cred.TTL,
			})
		}
		if len(ac.Credentials) > 0 {
			ac.Type = "api-key"
		}
		r.out.Consumers = append(r.out.Consumers, ac)
	}
	return nil
}

// isBudgetStatusAnonymousConsumer reports whether c is the plain fallback
// Consumer that convert makes for the budget status Route.
func isBudgetStatusAnonymousConsumer(c *kong.Consumer) bool {
	if c.Username != aimap.BudgetStatusAnonymousConsumer && c.CustomID != aimap.BudgetStatusAnonymousConsumer {
		return false
	}
	return len(c.Groups) == 0 && len(c.KeyAuthCredentials) == 0 && len(c.Plugins) == 0
}

// hasBudgetStatusRoute reports whether a Route of the source has the budget
// status plugin. Without one, a budget-status-anonymous Consumer is the user's.
func (r *Reverter) hasBudgetStatusRoute() bool {
	for i := range r.src.Services {
		for j := range r.src.Services[i].Routes {
			if isBudgetStatusRoute(r.routePlugins(&r.src.Services[i].Routes[j])) {
				return true
			}
		}
	}
	for i := range r.src.Routes {
		if isBudgetStatusRoute(r.routePlugins(&r.src.Routes[i])) {
			return true
		}
	}
	return false
}

// isSynthesizedAnonymousConsumer reports whether c matches exactly what
// convert.ensureAnonymousConsumer synthesizes: a consumer named "anonymous"
// (by username and/or custom_id) with a single
// request-termination(401, "Unauthorized") plugin, no credentials or groups.
// A hand-written "anonymous" consumer with any other shape is reverted
// normally.
func isSynthesizedAnonymousConsumer(c *kong.Consumer) bool {
	if c.Username != anonymousConsumerName && c.CustomID != anonymousConsumerName {
		return false
	}
	if len(c.Groups) > 0 || len(c.KeyAuthCredentials) > 0 {
		return false
	}
	if len(c.Plugins) != 1 {
		return false
	}
	p := c.Plugins[0]
	if p.Name != "request-termination" {
		return false
	}
	code := p.Config["status_code"]
	msg := p.Config["message"]
	statusOK := code == unauthorizedStatusCode || code == float64(unauthorizedStatusCode)
	return statusOK && msg == "Unauthorized" && len(p.Config) == 2
}
