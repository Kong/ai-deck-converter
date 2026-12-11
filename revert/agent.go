package revert

import (
	"fmt"

	"github.com/Kong/ai-deck-converter/internal/aigw"
	"github.com/Kong/ai-deck-converter/internal/aimap"
	"github.com/Kong/ai-deck-converter/internal/kong"
)

// revertAgent lifts a non-AI service route back into an AI Gateway agent: an
// ai-a2a-proxy plugin marks an "a2a" agent. The same plugin with the
// aimap.HTTPAgentAuthTag tag marks an "http" agent with upstream auth. Any
// other route is a plain "http" agent.
func (r *Reverter) revertAgent(svc *kong.Service, rt *kong.Route, name string,
	plugins, svcPlugins []kong.Plugin,
) error {
	a := aigw.Agent{
		Type:   "http",
		ID:     svc.ID,
		Name:   name,
		Labels: r.tagsToLabels(svc.Tags),
	}
	// The forward converter maps a disabled agent to a disabled Gateway Service;
	// lift that back so the round trip preserves enabled: false. Mirror the
	// forward guard (only carry the flag when explicitly disabled) to keep the
	// two directions symmetric.
	if svc.Enabled != nil && !*svc.Enabled {
		a.Enabled = svc.Enabled
	}
	certs, caCerts, err := r.upstreamTLS(fmt.Sprintf("agent %q", name), svc)
	if err != nil {
		return err
	}
	a.Config.Certificates, a.Config.CACertificates = certs, caCerts
	if a2a := findPlugin(plugins, "ai-a2a-proxy"); a2a != nil && hasTag(a2a.Tags, aimap.HTTPAgentAuthTag) {
		upstream, err := r.upstreamFromConfig(getMap(a2a.Config, "auth"), fmt.Sprintf("agent %q", name))
		if err != nil {
			return err
		}
		a.Config.Upstream = upstream
	} else if a2a != nil {
		a.Type = "a2a"
		a.Config.Logging = loggingFromBlockWithDefaults(getMap(a2a.Config, "logging"), false, true)
		a.Config.MaxRequestBodySize = getInt(a2a.Config, "max_request_body_size")
		a.Config.Proxy = proxyFromConfig(getMap(a2a.Config, "proxy_config"))
		upstream, err := r.upstreamFromConfig(getMap(a2a.Config, "auth"), fmt.Sprintf("agent %q", name))
		if err != nil {
			return err
		}
		a.Config.Upstream = upstream
	}

	up, err := r.upstreamOf(svc)
	if err != nil {
		return err
	}
	if up != nil {
		lifted, err := r.liftUpstream("agent", a.Name, up, svc)
		if err != nil {
			return err
		}
		a.Config.Targets, a.Config.Balancer = lifted.targets, lifted.balancer
		a.Config.Protocol, a.Config.Path = lifted.protocol, lifted.path
	} else if a.Config.URL = serviceURL(svc); a.Config.URL == "" {
		if err := r.warn("agent %q: service %q has no upstream url/host", name, svc.Name); err != nil {
			return err
		}
	}
	a.Config.Route = routeConfig(rt, name+"-route")

	refs, acls, authStrategies := r.authStrategyPolicyRefs(
		append(append([]kong.Plugin{}, plugins...), svcPlugins...),
	)
	a.Policies = refs
	a.Access.ACLs = acls
	a.Access.AuthStrategies = authStrategies

	r.out.Agents = append(r.out.Agents, a)
	return nil
}
