package convert

import (
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/Kong/ai-deck-converter/internal/aigw"
	"github.com/Kong/ai-deck-converter/internal/aimap"
	"github.com/Kong/ai-deck-converter/internal/kong"
)

// mcpConversionOnly is the MCP server mode that serves no MCP traffic of its
// own: it is a toolset exposed through the listeners that name it in
// config.sources. Its route is closed to clients by a gate plugin (see
// mcpToolsetGate).
const mcpConversionOnly = "conversion-only"

// mcpUpstreamServer is the MCP server mode of a third-party server. Only
// listeners call it, so its route carries the same gate as a conversion-only
// route.
const mcpUpstreamServer = "upstream-server"

// convertMCPServers translates AI Gateway MCP Servers into a Gateway Service +
// Route with an ai-mcp-proxy plugin (config.mode = the source type, one of
// conversion-only | conversion-listener | listener | passthrough-listener |
// upstream-server). Server access.acls become a Kong acl plugin on the route.
// Tool ACLs stay in the plugin config as default_acl and tools[].acl.
func (c *Converter) convertMCPServers() {
	// Which entries of c.out.Services belong to a conversion-only server, held
	// by index, not by name, so pruning can never remove a service that merely
	// shares a name with one (the shared model service is named
	// aimap.GatewayServiceName, which an MCP server is free to be called too).
	var conversionOnlyServices []int
	exposed := c.exposedSources()
	seenLower := map[string]string{}
	for i := range c.src.MCPServers {
		m := &c.src.MCPServers[i]
		src := issueSource(kindMCPServer, m.Name)
		c.convertEntity(src, func() error {
			if err := c.validateMCPServerName(src, m, seenLower); err != nil {
				return err
			}
			service, err := c.convertMCPServer(src, m, exposed)
			if err != nil {
				return err
			}
			if m.Type == mcpConversionOnly {
				conversionOnlyServices = append(conversionOnlyServices, len(c.out.Services))
			}
			c.out.Services = append(c.out.Services, service)
			return nil
		})
	}
	c.wireListenerSources()
	c.pruneUnexposedSources(conversionOnlyServices, exposed)
}

// mcpNamePattern is the Kong service and route schema. A name outside it
// produces a route the data plane rejects.
var mcpNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// validateMCPServerName rejects a name the Kong schemas cannot hold. It also
// rejects a name that differs only by ASCII case from an earlier server, from
// the release of aimap.FeatureMCPRouteIdentity.
func (c *Converter) validateMCPServerName(
	src ConversionIssueSource, m *aigw.MCPServer, seenLower map[string]string,
) error {
	if !mcpNamePattern.MatchString(m.Name) {
		return c.fail(src.at("name"), ConfigFieldInvalid,
			"MCP server %q has a name outside %q. A name with other characters "+
				"makes a Kong service or route the data plane rejects.",
			m.Name, `^[A-Za-z0-9._-]+$`)
	}
	if !c.supports(aimap.FeatureMCPRouteIdentity) {
		return nil
	}
	lower := strings.ToLower(m.Name)
	if first, ok := seenLower[lower]; ok {
		return c.fail(src.at("name"), ConfigFieldInvalid,
			"MCP server %q differs only by case from MCP server %q. "+
				"The Kong route name is the APE identity of the server. "+
				"Two servers cannot hold one identity.",
			m.Name, first)
	}
	seenLower[lower] = m.Name
	return nil
}

// mcpRouteName returns the implicit Kong route name of an MCP server. A
// release below aimap.FeatureMCPRouteIdentity adds the suffix "-route".
func (c *Converter) mcpRouteName(serverName string) string {
	if c.supports(aimap.FeatureMCPRouteIdentity) {
		return serverName
	}
	return serverName + "-route"
}

func (c *Converter) convertMCPServer(
	src ConversionIssueSource, m *aigw.MCPServer, exposed map[string]bool,
) (kong.Service, error) {
	route := buildRoute(m.Config.Route, c.mcpRouteName(m.Name))
	route.Source = source("mcp_server", m.Name, "config.route")
	if err := c.useRoute(src, kindMCPServer, m.Name, &route); err != nil {
		return kong.Service{}, err
	}
	if m.Type == mcpConversionOnly {
		// The DP re-enters this route to run a listener's tool call.
		// It adds the route path to the tool's config.url-relative path.
		// strip_path must remove that prefix before Kong adds the service path.
		if route.StripPath != nil && !*route.StripPath {
			c.warn(src.at("config.route.strip_path"), ConfigFieldOverridden,
				"MCP server %q of type %q has set strip_path set to false. "+
					"This will be ignored, and strip_path will be overridden to true "+
					"to enforce tool routing to behave as documented.",
				m.Name, m.Type)
			route.StripPath = new(true)
		}
	}
	plugin, err := c.mcpPlugin(src, m)
	if err != nil {
		return kong.Service{}, err
	}
	plugin.Source = source("mcp_server", m.Name, "config",
		kong.FieldMapping{GeneratedPrefix: "config.mode", SourcePrefix: "type"},
		kong.FieldMapping{GeneratedPrefix: "config.tools", SourcePrefix: "tools"},
		kong.FieldMapping{GeneratedPrefix: "config.proxy_config", SourcePrefix: "config.proxy"},
		kong.FieldMapping{GeneratedPrefix: "config.auth", SourcePrefix: "config.upstream.auth"},
		kong.FieldMapping{GeneratedPrefix: "config.auth.token_vault", SourcePrefix: "token_vault"},
		kong.FieldMapping{GeneratedPrefix: "config.rate_limiting", SourcePrefix: "rate_limiting"},
		kong.FieldMapping{GeneratedPrefix: "config.default_acl", SourcePrefix: "access.default_tool_acls"},
		kong.FieldMapping{GeneratedPrefix: "config.acl_attribute_type", SourcePrefix: "access.acl_attribute_type"},
		kong.FieldMapping{
			GeneratedPrefix: "config.access_token_claim_field",
			SourcePrefix:    "access.access_token_claim_field",
		},
		kong.FieldMapping{GeneratedPrefix: "config.server.tag", SourcePrefix: "config.server.tag"},
	)
	route.Plugins = append(route.Plugins, plugin)

	if !m.Access.ACLs.IsEmpty() && !aimap.MCPAccessAllowed(m.Type) {
		return kong.Service{}, c.fail(src.at("access.acls"), ConfigFieldInvalid,
			"MCP server %q has type %q; access.acls is only "+
				"supported for listener, conversion-listener, and passthrough-listener",
			m.Name, m.Type)
	}
	guard, err := c.scopedPlugins(src, m.Policies, m.Access.ACLs)
	if err != nil {
		return kong.Service{}, err
	}
	guard = sourceScopedPlugins(guard, "mcp_server", m.Name)
	route.Plugins = append(route.Plugins, guard...)

	// Metadata with a strategy gives openid-connect with
	// protected_resource_metadata. Metadata without a strategy gives
	// ai-mcp-oauth2. The route also serves the metadata endpoint path.
	authPlugins, err := c.mcpAuthStrategyPlugins(src, m, &route)
	if err != nil {
		return kong.Service{}, err
	}
	if m.Access.ACLAttributeType == "oauth_access_token" {
		fields := slices.DeleteFunc(aclFieldPaths("access.acls.", m.Access.ACLs), func(f string) bool {
			return strings.HasSuffix(f, "_when")
		})
		if len(fields) > 0 {
			c.warn(src.at(fields...), BehaviorMayDiffer,
				"MCP server %q sets acl_attribute_type oauth_access_token, but %s "+
					"is matched against consumers and consumer groups, not token claims. "+
					"A claim value there matches no caller and denies the request. "+
					"Move claim values to access.default_tool_acls, or use allow_when or deny_when on principal.",
				m.Name, strings.Join(fields, " and "))
		}
	}
	route.Plugins = append(route.Plugins, authPlugins...)
	if !m.Access.ACLs.IsEmpty() && !mcpRouteIdentifiesCaller(route.Plugins) && c.globalAuthPolicy() == nil {
		c.warn(src.at("access.acls"), BehaviorMayDiffer,
			"MCP server %q sets access.acls, but no plugin on its route identifies a consumer "+
				"or consumer group. The acl plugin has nothing to match and denies every request. "+
				"Add a key-auth or openid-connect auth strategy to access.auth_strategies.",
			m.Name)
	}
	// An unexposed conversion-only server is pruned below, so it gets no
	// gate and its policies cannot collide with one.
	if m.Type == mcpUpstreamServer || (m.Type == mcpConversionOnly && exposed[m.Name]) {
		// Kong allows one plugin per name on a route, so a policy of the
		// gate's type would collide with it; neither can be dropped without
		// either opening the route or losing the user's plugin.
		if slices.ContainsFunc(route.Plugins, func(p kong.Plugin) bool {
			return p.Name == aimap.MCPToolsetGatePlugin
		}) {
			return kong.Service{}, c.fail(src.at("policies"), ConfigFieldInvalid,
				"MCP server %q is %s, so its route carries a generated %q gate; "+
					"it cannot also have a %q policy",
				m.Name, m.Type, aimap.MCPToolsetGatePlugin, aimap.MCPToolsetGatePlugin)
		}
		route.Plugins = append(route.Plugins, mcpToolsetGate(m))
	}

	service := kong.Service{
		Name:   m.Name,
		ID:     m.ID,
		Routes: []kong.Route{route},
		Tags:   c.labelsToTags(m.Labels),
		Source: serviceURLSource("mcp_server", m.Name),
	}
	targetsMode := len(m.Config.Targets) > 0
	if targetsMode && m.UpstreamURL != "" {
		return kong.Service{}, c.fail(src.at("upstream_url", "config.targets"), ConfigFieldInvalid,
			"MCP server %q sets both upstream_url and config.targets; use one", m.Name)
	}
	if !targetsMode {
		if err := c.checkURLOnlyFields(src, mcpUpstreamTargets(m)); err != nil {
			return kong.Service{}, err
		}
	}
	if targetsMode && m.Type == "listener" {
		return kong.Service{}, c.fail(src.at("config.targets"), ConfigFieldInvalid,
			"MCP server %q has type listener, which does not support config.targets", m.Name)
	}
	if targetsMode {
		// ai-mcp-proxy sends a call of a tool with a host to that host, not to the Upstream.
		// mcpTools drops a tool without a description, so that tool is not checked.
		for i, tool := range m.Tools {
			if tool.Host != "" && tool.Description != "" {
				return kong.Service{}, c.fail(src.at(fmt.Sprintf("tools[%d].host", i)), ConfigFieldInvalid,
					"MCP server %q sets tools[%d].host, which bypasses config.targets", m.Name, i)
			}
		}
		if err := c.applyTargets(src, mcpUpstreamTargets(m), &service); err != nil {
			return kong.Service{}, err
		}
	} else if m.UpstreamURL != "" {
		service.URL = m.UpstreamURL
	} else {
		service.Host = placeholderHost
		if m.Type == "passthrough-listener" {
			c.warn(src.at("upstream_url"), MissingRequiredConfigField,
				"MCP server %q is passthrough-listener but has no upstream_url; using placeholder host %q",
				m.Name, placeholderHost)
		}
	}
	// Honor enabled: false, consistent with agents (convert/agent.go) and policies (convert/policy.go).
	// Without this, an MCP server an operator disabled still lowers to an active service + route +
	// ai-mcp-proxy plugin and keeps serving on every data plane.
	if m.Enabled != nil && !*m.Enabled {
		service.Enabled = m.Enabled
	}
	c.applyUpstreamTLS(src, &service, m.Config.Certificates, m.Config.CACertificates)
	return service, nil
}

// mcpToolsetGate closes the route of a conversion-only or upstream-server
// MCP server to clients. Such a
// server serves no MCP traffic of its own and cannot declare access itself
// (mcpAuthStrategyPlugins rejects auth on non-listener modes): its tools are only
// meant to be reached through the listeners that name it in config.sources.
// Without the gate its route would be reachable directly, on terms none of
// those listeners set -- bypassing their auth and ACLs alike.
//
// ai-mcp-proxy executes a listener's tool call by re-entering Kong's own proxy
// over a unix socket, so the gate lets exactly those requests through and
// answers 404 to everything else, hiding the route rather than advertising it
// with a 401. The plugin is tagged so revert recognizes it as generated (see
// aimap.MCPToolsetGateTag).
func mcpToolsetGate(m *aigw.MCPServer) kong.Plugin {
	return kong.Plugin{
		Name:   aimap.MCPToolsetGatePlugin,
		Config: aimap.MCPToolsetGateConfig(),
		Tags:   []string{aimap.MCPToolsetGateTag},
		Source: source("mcp_server", m.Name, "type"),
	}
}

// wireListenerSources implements the listener/source relationship. A `listener`
// MCP server exposes the tools of the source MCP servers named in its
// config.sources. On the DP this is expressed with tags: the listener plugin's
// server.tag (set by the CP from the listener id) selects a bucket, and each
// source plugin contributes its tools to that bucket via a matching entry in its
// own tags. So for every listener we take its server.tag and add it to the tags
// of each referenced source's ai-mcp-proxy plugin.
//
// A source referenced by more than one listener accumulates one tag per listener
// (it belongs to several buckets). A referenced source that is absent from the
// document (e.g. write-time validation of a single listener) is skipped.
func (c *Converter) wireListenerSources() {
	// Index each MCP server's ai-mcp-proxy plugin by service name. Pointers into
	// c.out.Services are stable now that every service has been appended.
	pluginByServer := make(map[string]*kong.Plugin)
	for si := range c.out.Services {
		svc := &c.out.Services[si]
		for ri := range svc.Routes {
			route := &svc.Routes[ri]
			for pi := range route.Plugins {
				if route.Plugins[pi].Name == "ai-mcp-proxy" {
					pluginByServer[svc.Name] = &route.Plugins[pi]
				}
			}
		}
	}

	for i := range c.src.MCPServers {
		m := &c.src.MCPServers[i]
		if m.Type != "listener" || len(m.Config.Sources) == 0 {
			continue
		}
		tag, _ := m.Config.Server["tag"].(string)
		if tag == "" {
			continue
		}
		for _, sourceName := range m.Config.Sources {
			if plugin, ok := pluginByServer[sourceName]; ok {
				plugin.Tags = addTag(plugin.Tags, tag)
			}
		}
	}
}

// exposedSources returns the names of the MCP servers that some listener in
// the document names in config.sources.
func (c *Converter) exposedSources() map[string]bool {
	exposed := map[string]bool{}
	for i := range c.src.MCPServers {
		m := &c.src.MCPServers[i]
		if m.Type != "listener" {
			continue
		}
		for _, sourceName := range m.Config.Sources {
			exposed[sourceName] = true
		}
	}
	return exposed
}

// pruneUnexposedSources drops conversion-only MCP servers that no listener in
// the document names in config.sources. Such a server reaches no client — its
// tools are only ever served through a listener — so its Service and Route
// exist solely as dead configuration: no listener re-enters it to execute its
// tools. It is never gated (see convertMCPServers), so it must never survive.
//
// Note this is a whole-document judgement. A conversion-only server converted
// on its own, with its listener in another document, has nothing here to
// associate with and is pruned.
func (c *Converter) pruneUnexposedSources(conversionOnlyServices []int, exposed map[string]bool) {
	// Collect first, in document order, so the warnings are deterministic.
	drop := make(map[int]bool, len(conversionOnlyServices))
	dropped := make(map[string]bool, len(conversionOnlyServices))
	for _, i := range conversionOnlyServices {
		name := c.out.Services[i].Name
		if exposed[name] {
			continue
		}
		c.warn(issueSource(kindMCPServer, name), ConfigFieldDropped,
			"MCP server %q is conversion-only but no listener names it in config.sources; "+
				"dropping its service and route", name)
		drop[i] = true
		dropped[name] = true
	}
	if len(drop) == 0 {
		return
	}

	kept := make([]kong.Service, 0, len(c.out.Services)-len(drop))
	for i := range c.out.Services {
		if drop[i] {
			continue
		}
		kept = append(kept, c.out.Services[i])
	}
	c.out.Services = kept
	// The Upstream of a dropped server has no Service that uses it.
	c.out.Upstreams = slices.DeleteFunc(c.out.Upstreams, func(up kong.Upstream) bool {
		return up.Source != nil && up.Source.EntityType == "mcp_server" && dropped[up.Source.EntityName]
	})
	c.pruneUnusedTokenVaultCallbackRoute()
}

// pruneUnusedTokenVaultCallbackRoute removes both Token Vault callback routes
// when no remaining service, model provider or credential manager uses a
// Token Vault.
func (c *Converter) pruneUnusedTokenVaultCallbackRoute() {
	for _, plugin := range c.out.Plugins {
		if plugin.Name == tokenVaultExchangePlugin {
			return
		}
	}
	for _, route := range c.out.Routes {
		if strings.HasPrefix(route.Name, aimap.TokenVaultCredentialManagerName+"-") {
			return
		}
	}
	for _, service := range c.out.Services {
		for _, route := range service.Routes {
			for _, plugin := range route.Plugins {
				auth, _ := plugin.Config["auth"].(map[string]any)
				if plugin.Name == "ai-mcp-proxy" && auth["provider"] == aimap.UpstreamAuthProviderTokenVault {
					return
				}
			}
		}
	}
	c.out.Routes = slices.DeleteFunc(c.out.Routes, func(r kong.Route) bool {
		return r.Name == aimap.TokenVaultCallbackName || r.Name == aimap.TokenVaultCallbackInitiateName
	})
}

// addTag appends tag to tags if absent, keeping the result sorted so conversion
// output is deterministic regardless of listener/source ordering.
func addTag(tags []string, tag string) []string {
	if slices.Contains(tags, tag) {
		return tags
	}
	tags = append(tags, tag)
	slices.Sort(tags)
	return tags
}

func (c *Converter) mcpPlugin(src ConversionIssueSource, m *aigw.MCPServer) (kong.Plugin, error) {
	cfg := map[string]any{"mode": m.Type}
	if m.Config.MaxRequestBodySize != nil {
		cfg["max_request_body_size"] = *m.Config.MaxRequestBodySize
	}
	if logging := loggingBlock(withLoggingDefaults(m.Config.Logging, true, false)); logging != nil {
		cfg["logging"] = logging
	}
	if _, ok := m.Config.Server["upstream_protocol_version"]; ok && !c.supports(aimap.FeatureMCPUpstreamProtocolVersion) {
		field := "config.server.upstream_protocol_version"
		return kong.Plugin{}, c.failUnsupported(src.at(field), aimap.FeatureMCPUpstreamProtocolVersion, field)
	}
	server := mcpServerConfigForPlugin(m.Config.Server)
	if c.mcpReentersKeyAuthRoute(m) {
		// The DP runs a tool call back through this route. key-auth rejects the
		// internal request without the client's key.
		if forward, ok := server["forward_client_headers"].(bool); ok && !forward {
			c.warn(src.at("config.server.forward_client_headers"), ConfigFieldOverridden,
				"MCP server %q of type %q uses a key-auth auth strategy and has "+
					"forward_client_headers set to false. This will be ignored, and "+
					"forward_client_headers will be overridden to true because ai-mcp-proxy "+
					"needs the client's key to execute tools.",
				m.Name, m.Type)
		}
		server["forward_client_headers"] = true
	}
	if len(server) > 0 {
		cfg["server"] = server
	}
	// proxy_config is honored by the plugin only in passthrough-listener mode,
	// but we pass it through whenever set and let the plugin validate.
	if pc := proxyConfigBlock(m.Config.Proxy); pc != nil {
		cfg["proxy_config"] = pc
	}
	if m.TokenVault != nil && !c.supports(aimap.FeatureMCPTokenVault) {
		return kong.Plugin{}, c.failUnsupported(src.at("token_vault"), aimap.FeatureMCPTokenVault, "token_vault")
	}
	// Upstream authentication (e.g. AWS SigV4) and Token Vault credential
	// resolution both lower to the plugin's auth record, which can only carry
	// one provider — a server declaring both cannot be represented.
	if m.TokenVault != nil && m.Config.Upstream != nil && m.Config.Upstream.Auth != nil {
		return kong.Plugin{}, c.fail(src.at("token_vault", "config.upstream.auth"), ConfigFieldInvalid,
			"MCP server %q: token_vault and config.upstream.auth are mutually exclusive "+
				"(both lower to the ai-mcp-proxy plugin's auth record)", m.Name)
	}
	tvDatastore, err := c.resolveMCPDatastore(src, m)
	if err != nil {
		return kong.Plugin{}, err
	}
	if tvDatastore != nil && m.TokenVault.Directory != "" {
		if _, ok := tvDatastore.Config["directory"]; ok {
			c.warn(src.at("token_vault.directory"), ConfigFieldIgnored,
				"Datastore %q overrides token_vault.directory of MCP server %q.", tvDatastore.Name, m.Name)
		}
	}
	// A present but empty token_vault block would otherwise lower to
	// auth.token_vault: {} — the plugin schema requires provider when the auth
	// provider is token_vault, so reject it the same way. The directory is
	// optional.
	if tv := m.TokenVault; tv != nil && tv.Provider == "" {
		return kong.Plugin{}, c.fail(src.at("token_vault.provider"), MissingRequiredConfigField,
			"MCP server %q: token_vault requires provider", m.Name)
	}
	// Token Vault credential resolution (auth.provider: token_vault); only
	// emitted when set.
	if tv := m.TokenVault; tv != nil {
		block := aimap.TokenVaultToPlugin(tv)
		if tvDatastore != nil {
			block, err = aimap.ApplyTokenVaultDatastore(block, tvDatastore)
			if err != nil {
				return kong.Plugin{}, c.fail(src.at("datastores"), ConfigFieldInvalid,
					"MCP server %q: %v", m.Name, err)
			}
		}
		if tvDatastore != nil {
			owner := fmt.Sprintf("MCP server %q", m.Name)
			routeSource := source(kindMCPServer, m.Name, "datastores")
			at := src.at("datastores[0].name")
			if err := c.ensureTokenVaultCallbackRoute(at, owner, tvDatastore, routeSource); err != nil {
				return kong.Plugin{}, err
			}
		}
		cfg["auth"] = map[string]any{
			"provider":    aimap.UpstreamAuthProviderTokenVault,
			"token_vault": block,
		}
	}
	// Upstream authentication (e.g. AWS SigV4) lowers to the plugin's auth
	// record; only emitted when set.
	auth, err := c.upstreamAuthBlock(src, m.Config.Upstream)
	if err != nil {
		return kong.Plugin{}, err
	}
	if auth != nil {
		cfg["auth"] = auth
	}
	if m.RateLimiting != nil {
		if !c.supports(aimap.FeatureMCPRateLimiting) {
			return kong.Plugin{}, c.failUnsupported(src.at("rate_limiting"), aimap.FeatureMCPRateLimiting, "rate_limiting")
		}
		if !aimap.MCPRateLimitingAllowed(m.Type) {
			return kong.Plugin{}, c.fail(src.at("rate_limiting"), ConfigFieldInvalid,
				"MCP server %q: rate_limiting is only valid on conversion-listener and passthrough-listener, not %q",
				m.Name, m.Type)
		}
		cfg["rate_limiting"] = aimap.MCPRateLimitingToPlugin(m.RateLimiting)
	}
	// tools_cache_ttl_seconds is required by the plugin in upstream-server mode.
	if m.Config.ToolsCacheTTLSeconds != nil {
		cfg["tools_cache_ttl_seconds"] = *m.Config.ToolsCacheTTLSeconds
	}
	setIfNotEmpty(cfg, "acl_attribute_type", m.Access.ACLAttributeType)
	setIfNotEmpty(cfg, "access_token_claim_field", m.Access.AccessTokenClaimField)
	toolACLs := m.Access.DefaultToolACLs
	if mixesACLPairs(toolACLs) {
		return kong.Plugin{}, c.fail(src.at(aclFieldPaths("access.default_tool_acls.", toolACLs)...),
			ConfigFieldInvalid,
			"MCP server %q: access.default_tool_acls must use "+
				"either allow and deny, or allow_when and deny_when", m.Name)
	}
	fields := celFieldPaths("access.default_tool_acls.", toolACLs)
	if len(fields) > 0 && !c.supports(aimap.FeatureMCPACLWhen) {
		return kong.Plugin{}, c.failUnsupported(src.at(fields...), aimap.FeatureMCPACLWhen, fields[0])
	}
	if acl := defaultACLBlock(toolACLs); acl != nil {
		cfg["default_acl"] = acl
	}
	// include_consumer_groups is set by default, mirroring aclPlugin() in convert/acl.go: AI Gateway's
	// only group-membership construct is consumer_groups (the converter never creates the legacy
	// per-consumer kong.db.acls rows the classic acl plugin checks by default; ai-mcp-proxy's own
	// subjects.lua ACL-subject extraction has the identical gap, defaulting to false), so allow/deny
	// entries naming a consumer_groups group would otherwise never match anything. Exception:
	// when acl_attribute_type is oauth_access_token, the plugin's schema hard-rejects
	// include_consumer_groups being set (and subjects.lua ignores it in that mode regardless), so
	// leave it unset there.
	if m.Access.ACLAttributeType != "oauth_access_token" {
		cfg["include_consumer_groups"] = true
	}
	if tools := c.mcpTools(src, m.Name, m.Tools); tools != nil {
		cfg["tools"] = tools
	}
	return kong.Plugin{
		Name:   "ai-mcp-proxy",
		Config: cfg,
		Tags:   c.labelsToTags(m.Labels),
	}, nil
}

// mcpRouteIdentifiesCaller reports whether a plugin on the route can set the
// consumer or groups that a Kong acl plugin matches. key-auth always resolves
// a consumer. openid-connect and ai-mcp-oauth2 set them only with a consumer
// or group claim. A disabled plugin sets nothing.
func mcpRouteIdentifiesCaller(plugins []kong.Plugin) bool {
	return slices.ContainsFunc(plugins, func(p kong.Plugin) bool {
		if p.Enabled != nil && !*p.Enabled {
			return false
		}
		switch p.Name {
		case "key-auth":
			return true
		case "openid-connect":
			return p.Config["consumer_claims"] != nil || p.Config["consumer_by"] != nil ||
				p.Config["authenticated_groups_claim"] != nil
		case "ai-mcp-oauth2":
			return p.Config["consumer_claim"] != nil || p.Config["consumer_groups_claim"] != nil
		}
		return false
	})
}

// mcpReentersKeyAuthRoute reports whether m is a conversion-listener behind a
// key-auth auth strategy. An unknown strategy fails the server later.
func (c *Converter) mcpReentersKeyAuthRoute(m *aigw.MCPServer) bool {
	if m.Type != "conversion-listener" || len(m.Access.AuthStrategies) == 0 {
		return false
	}
	idp := c.authStrategies[m.Access.AuthStrategies[0]]
	return idp != nil && idp.Type == "key-auth"
}

// mcpServerConfigForPlugin returns a shallow copy of the MCP server's server
// config for the ai-mcp-proxy plugin, so plugin-side handling never mutates the
// source document. server.tag (the listener bucket selector) is carried through
// as-is; the CP sets it from the listener id and wireListenerSources propagates
// it to the referenced source plugins' tags.
func mcpServerConfigForPlugin(server map[string]any) map[string]any {
	config := make(map[string]any, len(server))
	for key, value := range server {
		config[key] = value
	}
	return config
}

// mcpTools leaves out a tool without a description. ai-mcp-proxy requires
// one.
func (c *Converter) mcpTools(src ConversionIssueSource, serverName string, tools []aigw.MCPTool) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for i := range tools {
		t := &tools[i]
		tool := map[string]any{"name": t.Name}
		if t.Description == "" {
			c.warn(src.at(fmt.Sprintf("tools[%d].description", i)), MissingRequiredConfigField,
				"MCP server %q tool %q has no description; ai-mcp-proxy requires one",
				serverName, t.Name)
			continue
		}
		setIfNotEmpty(tool, "description", t.Description)
		setIfNotEmpty(tool, "method", t.Method)
		setIfNotEmpty(tool, "path", t.Path)
		setIfNotEmpty(tool, "scheme", t.Scheme)
		setIfNotEmpty(tool, "host", t.Host)
		setIfNotEmptyMap(tool, "headers", t.Headers)
		setIfNotEmptyMap(tool, "query", t.Query)
		setIfNotEmptyMap(tool, "request_body", t.RequestBody)
		setIfNotEmptyMap(tool, "responses", t.Responses)
		if len(t.Parameters) > 0 {
			tool["parameters"] = t.Parameters
		}
		setIfNotEmptyMap(tool, "annotations", t.Annotations)
		setIfNotEmptyMap(tool, "input_schema", t.InputSchema)
		setIfNotEmptyMap(tool, "output_schema", t.OutputSchema)
		// The tool is left out, so no client reaches it without its access
		// control.
		fields := celFieldPaths(fmt.Sprintf("tools[%d].access.acls.", i), t.Access.ACLs)
		if len(fields) > 0 && !c.supports(aimap.FeatureMCPACLWhen) {
			c.reportUnsupported(src.at(fields...), Warning, aimap.FeatureMCPACLWhen, fields[0])
			continue
		}
		if acl := aclConfig(t.Access.ACLs); acl != nil {
			tool["acl"] = acl
		}
		out = append(out, tool)
	}
	return out
}

func setIfNotEmpty(m map[string]any, key, val string) {
	if val != "" {
		m[key] = val
	}
}

func setIfNotEmptyMap(m map[string]any, key string, val map[string]any) {
	if len(val) > 0 {
		m[key] = val
	}
}

// resolveMCPDatastore returns the Datastore the server references, or nil when
// it has none. A token_vault without a known datastore fails the server.
func (c *Converter) resolveMCPDatastore(src ConversionIssueSource, m *aigw.MCPServer) (*aigw.Datastore, error) {
	if len(m.Datastores) == 0 {
		if m.TokenVault != nil {
			return nil, c.fail(src.at("datastores"), MissingRequiredConfigField,
				"MCP server %q: token_vault requires a %q datastore", m.Name, aimap.DatastoreTypeTokenVault)
		}
		return nil, nil
	}
	if len(m.Datastores) > 1 {
		return nil, c.fail(src.at("datastores"), ConfigFieldInvalid,
			"MCP server %q has %d datastores, but only one is allowed", m.Name, len(m.Datastores))
	}
	if m.TokenVault == nil {
		return nil, c.fail(src.at("datastores", "token_vault"), ConfigFieldInvalid,
			"MCP server %q references datastore %q, but datastores require token_vault",
			m.Name, m.Datastores[0].Name)
	}
	ds := c.datastores[m.Datastores[0].Name]
	if ds == nil {
		return nil, c.fail(src.at("datastores[0].name"), UndefinedReference,
			"MCP server %q references unknown datastore %q", m.Name, m.Datastores[0].Name)
	}
	return ds, nil
}

// ensureTokenVaultCallbackRoute adds the Token Vault callback route once. A
// later entity with a different connection fails, because one route cannot
// serve two connections.
//
// The /_vault path serves every enrollment path alone. Only
// secureTokenVaultCallbackRoute adds the start path as its own route, and
// only there does the openid-connect login run.
func (c *Converter) ensureTokenVaultCallbackRoute(
	at ConversionIssueSource, owner string, ds *aigw.Datastore, routeSource *kong.Source,
) error {
	config, err := aimap.ApplyTokenVaultDatastore(nil, ds)
	if err != nil {
		return c.fail(at, ConfigFieldInvalid, "%s: %v", owner, err)
	}
	for _, route := range c.out.Routes {
		if route.Name != aimap.TokenVaultCallbackName {
			continue
		}
		if !reflect.DeepEqual(route.Plugins[0].Config, config) {
			return c.fail(at, ConfigFieldInvalid,
				"%s references datastore %q, but another entity already "+
					"uses a different token-vault datastore", owner, ds.Name)
		}
		return nil
	}
	c.out.Routes = append(c.out.Routes, kong.Route{
		Name:      aimap.TokenVaultCallbackName,
		Paths:     []string{aimap.TokenVaultCallbackPath},
		Protocols: []string{"http", "https"},
		Plugins: []kong.Plugin{{
			Name:   aimap.TokenVaultCallbackName,
			Config: maps.Clone(config),
			Source: routeSource,
		}},
		Source: routeSource,
	})
	return nil
}
