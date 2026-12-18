package convert

import (
	"github.com/Kong/ai-deck-converter/internal/aigw"
	"github.com/Kong/ai-deck-converter/internal/aimap"
	"github.com/Kong/ai-deck-converter/internal/kong"
)

// convertAgents translates AI Gateway agents into a Gateway Service + Route.
// "a2a" agents additionally get an ai-a2a-proxy plugin. "http" agents are plain
// proxies, unless they set upstream auth.
func (c *Converter) convertAgents() {
	for i := range c.src.Agents {
		a := &c.src.Agents[i]
		src := issueSource(kindAgent, a.Name)
		c.convertEntity(src, func() error {
			return c.convertAgent(src, a)
		})
	}
}

func (c *Converter) convertAgent(src ConversionIssueSource, a *aigw.Agent) error {
	targetsMode := len(a.Config.Targets) > 0
	if targetsMode && a.Config.URL != "" {
		return c.fail(src.at("config.url", "config.targets"), ConfigFieldInvalid,
			"agent %q sets both config.url and config.targets; use one", a.Name)
	}
	if !targetsMode && a.Config.URL == "" {
		return c.fail(src.at("config.url"), MissingRequiredConfigField,
			"agent %q has no config.url or config.targets; the Service needs an upstream", a.Name)
	}
	if !targetsMode {
		if err := c.checkURLOnlyFields(src, agentUpstreamTargets(a)); err != nil {
			return err
		}
	}
	route := buildRoute(a.Config.Route, a.Name)
	route.Source = source("agent", a.Name, "config.route")
	if err := c.useRoute(src, kindAgent, a.Name, &route); err != nil {
		return err
	}

	guard, err := c.scopedPlugins(src, a.Policies, a.Access.ACLs)
	if err != nil {
		return err
	}
	guard = sourceScopedPlugins(guard, "agent", a.Name)
	guard = c.withRouteOnlyPolicies(src, kindAgent, a.Name, a.Policies, guard)
	route.Plugins = append(route.Plugins, guard...)

	authStrategyPlugins, err := c.scopedAuthStrategyPlugins(src, a.Access.AuthStrategies)
	if err != nil {
		return err
	}
	route.Plugins = append(route.Plugins, authStrategyPlugins...)

	switch a.Type {
	case "a2a":
		plugin, err := c.a2aPlugin(src, a)
		if err != nil {
			return err
		}
		plugin.Source = source("agent", a.Name, "config",
			kong.FieldMapping{GeneratedPrefix: "config.proxy_config", SourcePrefix: "config.proxy"},
			kong.FieldMapping{GeneratedPrefix: "config.auth", SourcePrefix: "config.upstream.auth"},
		)
		route.Plugins = append(route.Plugins, plugin)
	case "http":
		plugin, err := c.httpAgentAuthPlugin(src, a)
		if err != nil {
			return err
		}
		if plugin != nil {
			route.Plugins = append(route.Plugins, *plugin)
		}
	default:
		c.warn(src.at("type"), ConfigFieldOverridden,
			"agent %q has unknown type %q; treating as plain http proxy", a.Name, a.Type)
	}

	if len(authStrategyPlugins) > 0 {
		c.ensureAnonymousConsumer()
	}
	svc := kong.Service{
		Name:   a.Name,
		ID:     a.ID,
		URL:    a.Config.URL,
		Routes: []kong.Route{route},
		Tags:   c.labelsToTags(a.Labels),
		Source: serviceURLSource("agent", a.Name),
	}
	if targetsMode {
		if err := c.applyTargets(src, agentUpstreamTargets(a), &svc); err != nil {
			return err
		}
	}
	// A disabled agent maps to a disabled Gateway Service so the DP stops
	// proxying it. enabled defaults to true, so only emit the flag when the
	// agent is explicitly disabled to keep the output minimal.
	if a.Enabled != nil && !*a.Enabled {
		svc.Enabled = a.Enabled
	}
	c.applyUpstreamTLS(src, &svc, a.Config.Certificates, a.Config.CACertificates)
	c.out.Services = append(c.out.Services, svc)
	return nil
}

func (c *Converter) a2aPlugin(src ConversionIssueSource, a *aigw.Agent) (kong.Plugin, error) {
	cfg := map[string]any{}
	if logging := loggingBlock(withLoggingDefaults(a.Config.Logging, false, true)); logging != nil {
		// log_audits is an ai-mcp-proxy field; the ai-a2a-proxy schema has no
		// such key, so drop it to avoid emitting an unknown field.
		delete(logging, "log_audits")
		if len(logging) > 0 {
			cfg["logging"] = logging
		}
	}
	if a.Config.MaxRequestBodySize != nil {
		cfg["max_request_body_size"] = *a.Config.MaxRequestBodySize
	}
	if pc := proxyConfigBlock(a.Config.Proxy); pc != nil {
		cfg["proxy_config"] = pc
	}
	auth, err := c.upstreamAuthBlock(src, a.Config.Upstream)
	if err != nil {
		return kong.Plugin{}, err
	}
	if auth != nil {
		cfg["auth"] = auth
	}
	return kong.Plugin{Name: "ai-a2a-proxy", Config: cfg}, nil
}

// httpAgentAuthPlugin makes the plugin that signs the upstream request of an
// http agent. It returns nil when the agent has no upstream auth or when the
// output stays as before.
func (c *Converter) httpAgentAuthPlugin(src ConversionIssueSource, a *aigw.Agent) (*kong.Plugin, error) {
	u := a.Config.Upstream
	if u == nil || u.Auth == nil {
		return nil, nil
	}
	field := src.at("config.upstream.auth")
	if u.Auth.Type != aimap.UpstreamAuthTypeAWS {
		c.warn(field, ConfigFieldIgnored,
			"agent %q is type http. Upstream auth type %q is not supported, so Kong sends the request unsigned.",
			a.Name, u.Auth.Type)
		return nil, nil
	}
	if !c.supports(aimap.FeatureHTTPAgentUpstreamAuth) {
		c.reportUnsupported(field, Warning, aimap.FeatureHTTPAgentUpstreamAuth, "config.upstream.auth of an http agent")
		return nil, nil
	}
	auth, err := c.upstreamAuthBlock(src, u)
	if err != nil {
		return nil, err
	}
	return &kong.Plugin{
		Name:   "ai-a2a-proxy",
		Config: map[string]any{"auth": auth},
		Tags:   []string{aimap.HTTPAgentAuthTag},
		Source: source("agent", a.Name, "config",
			kong.FieldMapping{GeneratedPrefix: "config.auth", SourcePrefix: "config.upstream.auth"},
		),
	}, nil
}

// withLoggingDefaults returns a copy of l with statistics/payloads defaulted
// when unset, and audits/max_payload_size defaulted only when the caller's
// plugin schema supports them (indicated by the defaultAudits and
// defaultMaxPayloadSize flags). The result is never nil.
func withLoggingDefaults(l *aigw.Logging, defaultAudits, defaultMaxPayloadSize bool) *aigw.Logging {
	if l == nil {
		l = &aigw.Logging{}
	} else {
		l = &aigw.Logging{
			Statistics:     l.Statistics,
			Payloads:       l.Payloads,
			Audits:         l.Audits,
			MaxPayloadSize: l.MaxPayloadSize,
		}
	}
	if l.Statistics == nil {
		l.Statistics = boolPtr(aimap.DefaultLogStatistics)
	}
	if l.Payloads == nil {
		l.Payloads = boolPtr(aimap.DefaultLogPayloads)
	}
	if defaultAudits && l.Audits == nil {
		l.Audits = boolPtr(aimap.DefaultLogAudits)
	}
	if defaultMaxPayloadSize && l.MaxPayloadSize == nil {
		l.MaxPayloadSize = intPtr(aimap.DefaultMaxPayloadSize)
	}
	return l
}

// loggingBlock maps AI Gateway logging to the {log_statistics, log_payloads,
// max_payload_size} block used by the ai-a2a-proxy and ai-mcp-proxy plugins.
func loggingBlock(l *aigw.Logging) map[string]any {
	if l == nil {
		return nil
	}
	block := map[string]any{}
	if l.Statistics != nil {
		block["log_statistics"] = *l.Statistics
	}
	if l.Payloads != nil {
		block["log_payloads"] = *l.Payloads
	}
	if l.MaxPayloadSize != nil {
		block["max_payload_size"] = *l.MaxPayloadSize
	}
	if l.Audits != nil {
		block["log_audits"] = *l.Audits
	}
	if len(block) == 0 {
		return nil
	}
	return block
}

func intPtr(i int) *int { return &i }
