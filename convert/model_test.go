package convert

import (
	"strings"
	"testing"

	"github.com/Kong/ai-deck-converter/internal/aimap"
	"github.com/Kong/ai-deck-converter/internal/kong"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestPathParamCapturedAllSyntaxes(t *testing.T) {
	for _, path := range []string{
		"~/openai/(?<model>[^/]+)",
		"~/openai/(?P<model>[^/]+)",
		"~/openai/(?'model'[^/]+)",
	} {
		require.Truef(t, pathParamCaptured([]string{path}, "model", false), "path %q should be detected", path)
	}

	// A capture whose name does not match, a non-regex path, and a path with no
	// capture at all are all rejected.
	require.False(t, pathParamCaptured([]string{"~/openai/(?<other>[^/]+)"}, "model", false))
	require.False(t, pathParamCaptured([]string{"/openai/(?<model>[^/]+)"}, "model", false))
	require.False(t, pathParamCaptured([]string{"~/openai/[^/]+"}, "model", false))

	// Every path in the set must carry the capture.
	require.False(t, pathParamCaptured(
		[]string{"~/openai/(?<model>[^/]+)", "~/alt/(?<other>[^/]+)"}, "model", false))
}

const passthroughProviders = `
model_providers:
  - name: p
    type: openai
    config:
      auth:
        type: basic
        headers:
          - name: Authorization
            value: token
  - name: d
    type: databricks
    config:
      auth:
        type: basic
        headers:
          - name: Authorization
            value: token
`

// TestPassthroughRejects covers the passthrough shapes ai-proxy-advanced cannot serve, which the
// converter must reject rather than lower into a configuration the data plane throws away whole.
func TestPassthroughRejects(t *testing.T) {
	for name, tc := range map[string]struct{ model, want string }{
		"combined with another format": {
			`
  - name: multi
    formats: [{type: openai}, {type: passthrough}]
    targets: [{name: a, provider: p, config: {type: openai}}]`,
			"cannot be combined with other formats",
		},
		// Each type "model" model owns its own ai-proxy-advanced, told apart by the
		// ai-model FK the selector activates. A passthrough model has neither, so two of
		// them on one base path would be two plugins of the same name on one route.
		"two passthrough models on one base path": {
			`
  - name: first
    formats: [{type: passthrough}]
    targets: [{name: a, provider: p, config: {type: openai}}]
  - name: second
    type: api
    formats: [{type: passthrough}]
    targets: [{name: b, provider: p, config: {type: openai}}]`,
			"a passthrough model cannot share route path",
		},
		// Different auth strategies split the route group, but both routes still
		// match the same requests.
		"two passthrough models on one base path with different auth": {
			`
  - name: a
    formats: [{type: passthrough}]
    config: {route: {paths: [/ai]}}
    targets: [{name: t, provider: p, config: {type: openai}}]
  - name: b
    formats: [{type: passthrough}]
    access: {auth_strategies: [key]}
    config: {route: {paths: [/ai]}}
    targets: [{name: t2, provider: p, config: {type: openai}}]`,
			"a passthrough model cannot share route path",
		},
		// The body is forwarded unchanged, so an openai body cannot reach anthropic.
		"targets with different client formats": {
			`
  - name: mixed
    formats: [{type: passthrough}]
    targets:
      - {name: a, provider: p, config: {type: openai}}
      - {name: b, provider: p, config: {type: anthropic}}`,
			"every target must speak openai, not anthropic",
		},
		"semantic balancer": {
			`
  - name: sem
    formats: [{type: passthrough}]
    config: {balancer: {algorithm: semantic}}
    targets: [{name: a, provider: p, config: {type: openai}}]`,
			"cannot use the semantic balancer algorithm",
		},
		"databricks without upstream_url": {
			`
  - name: db
    formats: [{type: passthrough}]
    targets: [{name: a, provider: d, config: {type: databricks, workspace_instance_id: w}}]`,
			"requires upstream_url for databricks",
		},
	} {
		t.Run(name, func(t *testing.T) {
			// A databricks target without upstream_url is left out with a
			// warning. The model then has no target and fails.
			_, _, err := convertDoc([]byte("models:"+tc.model+passthroughProviders), true)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

// Two passthrough models on one route path leave out the later model.
func TestPassthroughSharedPathIsRoutingConflict(t *testing.T) {
	result, err := Convert([]byte(`models:
  - name: first
    formats: [{type: passthrough}]
    targets: [{name: a, provider: p, config: {type: openai}}]
  - name: second
    formats: [{type: passthrough}]
    targets: [{name: b, provider: p, config: {type: openai}}]`+passthroughProviders), testOptions)
	require.NoError(t, err)
	require.Len(t, result.Issues, 1, "the route check reports no second issue")
	requireIssue(t, result.Issues, Error, RoutingConflict, kindModel, "second", "config.route.paths")
}

// TestPassthroughIgnoresCapabilities pins that a passthrough model serves one route on its bare
// base path, on every method, whatever capabilities it declares -- none, or ones (video) that
// would otherwise add routes of their own.
func TestPassthroughIgnoresCapabilities(t *testing.T) {
	for _, caps := range []string{"[]", "[generate, video, realtime]"} {
		out, warnings, err := convertYAML([]byte(`
models:
  - name: pt
    capabilities: ` + caps + `
    formats: [{type: passthrough}]
    config: {route: {paths: [/ai]}}
    targets: [{name: a, provider: p, config: {type: openai}}]
` + passthroughProviders))
		require.NoError(t, err, caps)
		require.Empty(t, warnings, caps)
		doc := string(out)
		require.Contains(t, doc, "name: openai-passthrough\n        paths:\n          - /ai\n        strip_path: false", caps)
		require.Equal(t, 1, strings.Count(doc, "name: ai-proxy-advanced"), caps)
		require.NotContains(t, doc, "lifecycle", caps)
	}
}

// TestPassthroughIsRouteScopedAndWarnsAboutPromptReadingPolicies pins the shape a passthrough
// model lowers to: no ai-model-selector and no ai-model FK anywhere, since nothing can set
// ctx.ai_model for a body the selector cannot read, plus a warning for each policy -- the
// model's own or a global one -- that needs the normalized LLM shape the model no longer produces.
func TestPassthroughIsRouteScopedAndWarnsAboutPromptReadingPolicies(t *testing.T) {
	out, warnings, err := convertYAML([]byte(`
models:
  - name: pt
    type: model
    capabilities: [generate]
    formats: [{type: passthrough}]
    config: {route: {paths: [/ai]}}
    policies: [guard, transform, logs, cache]
    targets:
      - name: gpt-a
        provider: p
        config: {type: openai}
policies:
  - {name: guard, type: ai-prompt-guard, config: {allow_patterns: ["^safe"]}}
  - {name: transform, type: ai-request-transformer, config: {prompt: rewrite}}
  - {name: logs, type: http-log, config: {http_endpoint: "https://logs.internal/x"}}
  - {name: cache, type: ai-semantic-cache, config: {}}
  - {name: lakera, type: ai-lakera-guard, global: true, config: {}}
` + passthroughProviders))
	require.NoError(t, err)

	doc := string(out)
	require.NotContains(t, doc, "ai-model-selector",
		"the selector reads a fixed request shape; a passthrough body has none")
	require.NotContains(t, doc, "model_alias",
		"ai-proxy-advanced refuses model_alias alongside the passthrough route_type")
	require.NotContains(t, doc, "model: pt", "nothing sets ctx.ai_model, so no plugin may be model-scoped")
	require.Contains(t, doc, "route_type: passthrough")
	require.Contains(t, doc, "name: pt", "the ai_models row is the model identity and stays")

	// Only the policies that read the normalized shape are reported: one that works on raw
	// bytes and one that never looks at the body are both fine as they are.
	require.Len(t, warnings, 3)
	require.Contains(t, warnings[0], `policy "guard" (ai-prompt-guard) may not work properly`)
	require.Contains(t, warnings[1], `policy "cache" (ai-semantic-cache) may not work properly`)
	require.Contains(t, warnings[2], `policy "lakera" (ai-lakera-guard) may not work properly`)
}

// TestPassthroughWarnsAboutSanitizerOnlyWhenItAnonymizesCredentials pins that ai-sanitizer is
// reported only when the anonymize list the data plane ends up with includes credentials.
func TestPassthroughWarnsAboutSanitizerOnlyWhenItAnonymizesCredentials(t *testing.T) {
	for anonymize, warns := range map[string]bool{
		"":                                      true, // the data plane defaults to all_and_credentials
		"anonymize: null":                       true,
		"anonymize: [all_and_credentials]":      true,
		"anonymize: [phone, credentials]":       true,
		"anonymize: [phone, email]":             false,
		"anonymize: [all]":                      false,
		"anonymize: [all, all_and_credentials]": true,
		"anonymize: [all, credentials]":         true,
	} {
		_, warnings, err := convertDoc([]byte(`
models:
  - name: pt
    formats: [{type: passthrough}]
    config: {route: {paths: [/ai]}}
    policies: [san]
    targets: [{name: t, provider: p, config: {type: openai}}]
policies:
  - name: san
    type: ai-sanitizer
    config: {`+anonymize+`}
`+passthroughProviders), false)
		require.NoError(t, err, anonymize)
		if warns {
			require.Len(t, warnings, 1, anonymize)
			require.Contains(t, warnings[0], `policy "san" (ai-sanitizer) may not work properly`, anonymize)
		} else {
			require.Empty(t, warnings, anonymize)
		}
	}
}

// TestPassthroughWarnsAboutProvidersWithoutNativeFormat pins that a passthrough target whose
// provider has no llm_format of its own is reported, since usage extraction may find nothing.
func TestPassthroughWarnsAboutProvidersWithoutNativeFormat(t *testing.T) {
	for providerType, warns := range map[string]bool{
		"openai":      false,
		"anthropic":   false,
		"bedrock":     false,
		"cohere":      false,
		"gemini":      false,
		"huggingface": false,
		"azure":       true,
		"mistral":     true,
		"sagemaker":   true,
	} {
		_, warnings, err := convertDoc([]byte(`
models:
  - name: pt
    formats: [{type: passthrough}]
    config: {route: {paths: [/ai]}}
    targets: [{name: t, provider: p, config: {type: `+providerType+`}}]
`+passthroughProviders), false)
		require.NoError(t, err, providerType)
		if warns {
			require.Len(t, warnings, 1, providerType)
			require.Contains(t, warnings[0], `provider type "`+providerType+`" has no native llm_format`)
		} else {
			require.Empty(t, warnings, providerType)
		}
	}

	_, _, err := convertDoc([]byte(`
models:
  - name: pt
    formats: [{type: passthrough}]
    config: {route: {paths: [/ai]}}
    targets: [{name: t, provider: p, config: {type: azure}}]
`+passthroughProviders), true)
	require.ErrorContains(t, err, "has no native llm_format")
}

// TestPassthroughAllowsHostDisambiguatedModels pins that two passthrough models on one base
// path convert when their hosts tell them apart.
func TestPassthroughAllowsHostDisambiguatedModels(t *testing.T) {
	_, _, err := convertDoc([]byte(`models:
  - name: a
    formats: [{type: passthrough}]
    config: {route: {paths: [/ai], hosts: [a.example]}}
    targets: [{name: t, provider: p, config: {type: openai}}]
  - name: b
    formats: [{type: passthrough}]
    config: {route: {paths: [/ai], hosts: [b.example]}}
    targets:
      - {name: g, provider: p, config: {type: gemini}}
`+passthroughProviders), false)
	require.NoError(t, err)
}

const overrideProvider = `
model_providers:
  - name: openai-prod
    type: openai
    config:
      auth: {type: basic, headers: [{name: Authorization, value: x}]}
`

func TestModelWarnsRouteNameOverride(t *testing.T) {
	src := `models:
  - name: m
    capabilities: [generate, embeddings]
    config: {route: {name: custom, paths: [/ai]}}
    targets: [{name: t, provider: openai-prod, config: {type: openai}}]
` + overrideProvider
	_, warnings, err := convertDoc([]byte(src), false)
	require.NoError(t, err)
	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], `sets config.route.name to "custom"`)

	_, _, err = convertDoc([]byte(src), true)
	require.Error(t, err)
}

func TestModelWarnsLogStatisticsOverride(t *testing.T) {
	src := `models:
  - name: m
    capabilities: [generate, audio]
    config:
      route: {paths: [/ai]}
      logging: {statistics: true}
    targets: [{name: t, provider: openai-prod, config: {type: openai}}]
` + overrideProvider
	out, warnings, err := convertYAML([]byte(src))
	require.NoError(t, err)
	require.Len(t, warnings, 3, "one warning per affected route")
	for i, route := range []string{"openai-audio-speech", "openai-audio-transcribe", "openai-audio-translate"} {
		require.Contains(t, warnings[i], `ignored on the "`+route+`" route`)
		require.Contains(t, warnings[i], "log_statistics will be overridden to false")
	}
	require.Contains(t, string(out), "log_statistics: true", "chat route keeps the user value")

	_, _, err = convertDoc([]byte(src), true)
	require.Error(t, err)
}

func TestModelDoesNotWarnLogStatisticsWhenSupportedOrUnset(t *testing.T) {
	for name, src := range map[string]string{
		"supported": `models:
  - name: m
    capabilities: [generate]
    config: {route: {paths: [/ai]}, logging: {statistics: true}}
    targets: [{name: t, provider: openai-prod, config: {type: openai}}]
`,
		"defaulted": `models:
  - name: m
    capabilities: [audio]
    config: {route: {paths: [/ai]}}
    targets: [{name: t, provider: openai-prod, config: {type: openai}}]
`,
	} {
		t.Run(name, func(t *testing.T) {
			_, warnings, err := convertDoc([]byte(src+overrideProvider), true)
			require.NoError(t, err)
			require.Empty(t, warnings)
		})
	}
}

func convertRealtimeDocument(t *testing.T, src string) (*kong.Document, []string) {
	t.Helper()
	doc, warnings, err := convertDoc([]byte(src), false)
	require.NoError(t, err)
	return doc, warnings
}

func routeByName(t *testing.T, doc *kong.Document, name string) (kong.Service, kong.Route) {
	t.Helper()
	for _, svc := range doc.Services {
		for _, route := range svc.Routes {
			if route.Name == name {
				return svc, route
			}
		}
	}
	t.Fatalf("route %q not found", name)
	return kong.Service{}, kong.Route{}
}

func pluginsOnRoute(doc *kong.Document, route string) []kong.Plugin {
	var out []kong.Plugin
	for _, p := range doc.Plugins {
		if p.Route != nil && string(*p.Route) == route {
			out = append(out, p)
		}
	}
	return out
}

func TestRealtimeRouteUsesWebSocketTransport(t *testing.T) {
	src := `models:
  - name: m
    capabilities: [generate, realtime]
    config:
      route:
        paths: [/ai]
        methods: [GET, POST]
        protocols: [https, wss]
    targets: [{name: t, provider: openai-prod, config: {type: openai}}]
` + overrideProvider
	doc, warnings := convertRealtimeDocument(t, src)

	httpService, chat := routeByName(t, doc, "openai-chat")
	require.Equal(t, aimap.GatewayServiceName, httpService.Name)
	require.Equal(t, []string{"GET", "POST"}, chat.Methods)
	require.Equal(t, []string{"https"}, chat.Protocols, "each route keeps the protocols of its transport")

	wsService, realtime := routeByName(t, doc, "openai-realtime")
	require.Equal(t, aimap.GatewayWebSocketServiceName, wsService.Name)
	require.Equal(t, aimap.GatewayWebSocketServiceURL, wsService.URL)
	require.Nil(t, realtime.Methods)
	require.Equal(t, []string{"wss"}, realtime.Protocols, "each route keeps the protocols of its transport")

	plugins := pluginsOnRoute(doc, "openai-realtime")
	require.Len(t, plugins, 1, "no ai-model-selector on the WebSocket route")
	require.Equal(t, "ai-proxy-advanced", plugins[0].Name)
	require.Nil(t, plugins[0].Model)
	require.Equal(t, []string{"wss"}, plugins[0].Protocols)

	// Protocols of both transports give no override warning.
	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], `ignored on the WebSocket route "openai-realtime"`)

	_, _, err := convertDoc([]byte(src), true)
	require.Error(t, err)
}

func TestRealtimeRouteMapsProtocolsOfOtherTransport(t *testing.T) {
	src := `models:
  - name: m
    capabilities: [generate, realtime]
    config:
      route:
        paths: [/ai]
        protocols: [https]
    targets: [{name: t, provider: openai-prod, config: {type: openai}}]
` + overrideProvider
	doc, warnings := convertRealtimeDocument(t, src)

	_, chat := routeByName(t, doc, "openai-chat")
	require.Equal(t, []string{"https"}, chat.Protocols)
	_, realtime := routeByName(t, doc, "openai-realtime")
	require.Equal(t, []string{"wss"}, realtime.Protocols, "https maps to its WebSocket counterpart")

	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], `overridden to [wss] on the "openai-realtime" route`)
}

func TestWildcardProtocolsSelectEndpoints(t *testing.T) {
	for _, tc := range []struct {
		protocols      string
		http, realtime bool
	}{
		{"", true, false},
		{"protocols: [https]", true, false},
		{"protocols: [https, wss]", true, true},
		{"protocols: [wss]", false, true},
	} {
		t.Run(tc.protocols, func(t *testing.T) {
			src := `models:
  - name: m
    capabilities: ["*"]
    config:
      route:
        paths: [/ai]
        ` + tc.protocols + `
    targets: [{name: t, provider: openai-prod, config: {type: openai}}]
` + overrideProvider
			result, err := Convert([]byte(src), testOptions)
			require.NoError(t, err)
			require.Empty(t, result.Issues)
			names := map[string]bool{}
			for _, svc := range result.Output.Services {
				for _, rt := range svc.Routes {
					names[rt.Name] = true
				}
			}
			require.Equal(t, tc.http, names["openai-chat"])
			require.Equal(t, tc.realtime, names["openai-realtime"])
		})
	}
}

func TestWildcardProtocolsWithNoEndpointFailModel(t *testing.T) {
	src := []byte(`models:
  - name: m
    capabilities: ["*"]
    config: {route: {paths: [/ai], protocols: [grpc]}}
    targets: [{name: t, provider: openai-prod, config: {type: openai}}]
` + overrideProvider)
	result, err := Convert(src, testOptions)
	require.NoError(t, err)
	requireIssue(t, result.Issues, Error, ConfigFieldInvalid, kindModel, "m", "config.route.protocols")
	require.Empty(t, result.Output.Services)
}

func TestWildcardProtocolsBlameOnlyWhenTheyLeaveOutEndpoints(t *testing.T) {
	// A mistral target has no API capability. The model has no endpoint
	// with or without protocols, so the protocols get no issue.
	apiModel := func(protocols string) []byte {
		return []byte(`models:
  - name: m
    type: api
    capabilities: ["*"]
    config: {route: {paths: [/ai]` + protocols + `}}
    targets: [{name: t, provider: mistral-prod}]
model_providers:
  - name: mistral-prod
    type: mistral
    config:
      auth: {type: bearer, token: key}
`)
	}
	withoutProtocols, err := Convert(apiModel(""), testOptions)
	require.NoError(t, err)
	withProtocols, err := Convert(apiModel(", protocols: [http, https]"), testOptions)
	require.NoError(t, err)
	require.Equal(t, withoutProtocols.Issues, withProtocols.Issues)

	// wss selects only realtime, which two auth strategies cannot protect.
	src := []byte(`models:
  - name: m
    capabilities: ["*"]
    config: {route: {paths: [/ai], protocols: [wss]}}
    access: {auth_strategies: [okta-oidc, key-auth-default]}
    targets: [{name: t, provider: openai-prod, config: {type: openai}}]
auth_strategies:
  - name: okta-oidc
    type: openid-connect
    config: {issuer: https://dev-123456.okta.com/oauth2/default}
  - name: key-auth-default
    type: key-auth
    config: {key_names: [x-api-key]}
` + overrideProvider)
	result, err := Convert(src, testOptions)
	require.NoError(t, err)
	issue := requireIssue(t, result.Issues, Error, ConfigFieldInvalid, kindModel, "m", "config.route.protocols")
	require.Contains(t, issue.Reason, "cannot protect the WebSocket endpoints")
}

func TestWildcardProtocolsEmptyFormatWithoutIssue(t *testing.T) {
	// wss leaves the anthropic format no endpoint. The openai format keeps
	// realtime, so the model converts with no issue.
	src := []byte(`models:
  - name: m
    capabilities: ["*"]
    formats: [{type: anthropic}, {type: openai}]
    config: {route: {paths: [/ai], protocols: [wss]}}
    targets: [{name: t, provider: openai-prod, config: {type: openai}}]
` + overrideProvider)
	result, err := Convert(src, testOptions)
	require.NoError(t, err)
	require.Empty(t, result.Issues)
	_, realtime := routeByName(t, result.Output, "openai-realtime")
	require.Equal(t, []string{"wss"}, realtime.Protocols)

	// A format that no target supports still gets the warning.
	src = []byte(`models:
  - name: m
    capabilities: ["*"]
    formats: [{type: cohere}, {type: openai}]
    config: {route: {paths: [/ai], protocols: [wss]}}
    targets: [{name: t, provider: openai-prod, config: {type: openai}}]
` + overrideProvider)
	result, err = Convert(src, testOptions)
	require.NoError(t, err)
	requireIssue(t, result.Issues, Warning, ConfigFieldDropped, kindModel, "m", "formats[0].type")
}

func TestRealtimeRoutesAreNotSharedBetweenModels(t *testing.T) {
	doc, warnings := convertRealtimeDocument(t, `models:
  - name: a
    capabilities: [realtime]
    targets: [{name: t, provider: openai-prod, config: {type: openai}}]
  - name: b
    capabilities: [realtime]
    targets: [{name: t, provider: openai-prod, config: {type: openai}}]
`+overrideProvider)
	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], `route "openai-realtime-2" of model "b" can match the same requests`)
	require.Len(t, doc.Services, 1, "no HTTP Service without HTTP routes")
	require.Equal(t, aimap.GatewayWebSocketServiceName, doc.Services[0].Name)
	require.Len(t, doc.Services[0].Routes, 2)
}

func TestRealtimeRouteAuthStrategyHasNoAnonymousFallback(t *testing.T) {
	const strategies = `
auth_strategies:
  - {name: oidc, type: openid-connect, config: {issuer: https://idp.example.com}}
  - {name: keys, type: key-auth, config: {}}
`
	doc, warnings := convertRealtimeDocument(t, `models:
  - name: m
    capabilities: [realtime]
    access: {auth_strategies: [oidc]}
    targets: [{name: t, provider: openai-prod, config: {type: openai}}]
`+overrideProvider+strategies)
	require.Empty(t, warnings)
	require.Empty(t, doc.Consumers, "request-termination cannot run on WebSocket routes")
	var auth *kong.Plugin
	for _, p := range pluginsOnRoute(doc, "openai-realtime") {
		if p.Name == "openid-connect" {
			auth = &p
		}
	}
	require.NotNil(t, auth)
	require.NotContains(t, auth.Config, "anonymous")
	require.Equal(t, []string{"ws", "wss"}, auth.Protocols)

	_, _, err := convertDoc([]byte(`models:
  - name: m
    capabilities: [realtime]
    access: {auth_strategies: [oidc, keys]}
    targets: [{name: t, provider: openai-prod, config: {type: openai}}]
`+overrideProvider+strategies), false)
	require.ErrorContains(t, err, "supports only one auth strategy")
}

func TestRealtimeRouteSkipsPluginsWithoutWebSocketSupport(t *testing.T) {
	src := `models:
  - name: m
    capabilities: [generate, realtime]
    policies: [guard]
    access: {acls: {allow: [premium]}}
    targets: [{name: t, provider: openai-prod, config: {type: openai}}]
policies:
  - {type: ai-prompt-guard, name: guard, config: {deny_patterns: [forbidden]}}
` + overrideProvider
	doc, warnings := convertRealtimeDocument(t, src)

	var realtimeNames []string
	for _, p := range pluginsOnRoute(doc, "openai-realtime") {
		realtimeNames = append(realtimeNames, p.Name)
	}
	require.ElementsMatch(t, []string{"ai-proxy-advanced", "acl"}, realtimeNames)

	var chatNames []string
	for _, p := range pluginsOnRoute(doc, "openai-chat") {
		chatNames = append(chatNames, p.Name)
	}
	require.Contains(t, chatNames, "ai-prompt-guard", "the HTTP route keeps the policy")

	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], `plugin "ai-prompt-guard", which does not support the ws and wss protocols`)

	_, _, err := convertDoc([]byte(src), true)
	require.Error(t, err)
}

func TestBodySizeOrDefault(t *testing.T) {
	size := func(v int) *int { return &v }
	for name, tc := range map[string]struct {
		in   *int
		want int
	}{
		"unset":             {in: nil, want: aimap.DefaultMaxBodySize},
		"zero is unlimited": {in: size(0), want: 0},
		"below default":     {in: size(1048576), want: aimap.DefaultMaxBodySize},
		"above default":     {in: size(16777216), want: 16777216},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, bodySizeOrDefault(tc.in))
		})
	}
}

func TestSelectorConfigBodySize(t *testing.T) {
	for name, tc := range map[string]struct {
		sizes []int
		want  any
	}{
		"largest wins":           {sizes: []int{8388608, 16777216}, want: 16777216},
		"zero wins over largest": {sizes: []int{16777216, 0}, want: 0},
		"only zero":              {sizes: []int{0}, want: 0},
	} {
		t.Run(name, func(t *testing.T) {
			g := &routeGroup{}
			for _, size := range tc.sizes {
				g.addSelector(map[string]any{"source": "body", "body_path": "model", "max_request_body_size": size})
			}
			require.Equal(t, tc.want, g.selectorConfig()["max_request_body_size"])
		})
	}
}

func TestDefaultRouteMethods(t *testing.T) {
	src := []byte(`
models:
  - display_name: GPT-5.2
    id: 5b3e8cba-2cb7-4fd4-888e-20a6727230f2
    name: gpt-5-2
    type: model
    enabled: true
    capabilities: [generate]
    formats:
      - type: openai
    config:
      route:
        paths: [/ai]
      response_streaming: allow
    targets:
      - name: gpt-5.2
        provider: openai-prod
        config:
          type: openai
          temperature: 1.0
          max_tokens: 1024
    policies: []
    access:
      acls: {allow: [], deny: []}
model_providers:
  - name: openai-prod
    type: openai
    display_name: OpenAI Prod
    config:
      auth:
        type: basic
        headers:
          - name: Authorization
            value: "{vault://ai/openai-token}"
`)
	doc, warnings, err := convertDoc(src, true)

	require.NotNil(t, doc)
	require.NoError(t, err)
	require.Empty(t, warnings)

	docYaml, err := doc.ToYAML()
	require.NoError(t, err)
	require.NoError(t, yaml.Unmarshal(docYaml, &doc), "parse output")
	require.Equal(t, []string{"POST", "OPTIONS"}, doc.Services[0].Routes[0].Methods)
}

const bedrockProvider = `
model_providers:
  - name: b
    type: bedrock
    config:
      auth:
        type: aws
        access_key_id: id
        secret_access_key: secret
`

func TestBedrockMantleEndpointType(t *testing.T) {
	for name, tc := range map[string]struct {
		model string
		// belowGate converts for a release without
		// aimap.FeatureMantleStandardPath.
		belowGate bool
		warnings  int
		routes    int
	}{
		"mantle with bedrock format": {
			`
  - name: m
    capabilities: [generate]
    formats: [{type: bedrock}]
    targets: [{name: a, provider: b, config: {type: bedrock, region: us-east-1, endpoint_type: mantle}}]`,
			false, 1, 0,
		},
		// The openai format serves the mantle target. The runtime target
		// also serves the bedrock routes. Both targets share the openai chat
		// route, which also takes the bedrock /openai/v1/chat/completions path.
		"mantle with bedrock and openai formats": {
			`
  - name: m
    capabilities: [generate]
    formats: [{type: bedrock}, {type: openai}]
    targets:
      - {name: a, provider: b, config: {type: bedrock, region: us-east-1}}
      - {name: c, provider: b, config: {type: bedrock, region: us-east-1, endpoint_type: mantle}}`,
			false, 0, 4,
		},
		// Below the gate the mantle target serves the /v1 and /openai/v1 paths
		// only. It gets its own openai route, so the model has two more routes.
		"mantle below the gate": {
			`
  - name: m
    capabilities: [generate]
    formats: [{type: bedrock}, {type: openai}]
    targets:
      - {name: a, provider: b, config: {type: bedrock, region: us-east-1}}
      - {name: c, provider: b, config: {type: bedrock, region: us-east-1, endpoint_type: mantle}}`,
			true, 0, 6,
		},
		// Passthrough forwards the provider's native format, which is bedrock here.
		"mantle with passthrough format": {
			`
  - name: m
    formats: [{type: passthrough}]
    targets: [{name: a, provider: b, config: {type: bedrock, region: us-east-1, endpoint_type: mantle}}]`,
			false, 1, 0,
		},
		"mantle with bedrock after openai": {
			`
  - name: m
    capabilities: [generate]
    formats: [{type: openai}, {type: bedrock}]
    targets: [{name: a, provider: b, config: {type: bedrock, region: us-east-1, endpoint_type: mantle}}]`,
			false, 0, 1,
		},
		"mantle with openai format": {
			`
  - name: m
    capabilities: [generate]
    formats: [{type: openai}]
    targets: [{name: a, provider: b, config: {type: bedrock, region: us-east-1, endpoint_type: mantle}}]`,
			false, 0, 1,
		},
		"runtime with bedrock format": {
			`
  - name: m
    capabilities: [generate]
    formats: [{type: bedrock}]
    targets: [{name: a, provider: b, config: {type: bedrock, region: us-east-1, endpoint_type: runtime}}]`,
			false, 0, 4,
		},
		"endpoint type absent with bedrock format": {
			`
  - name: m
    capabilities: [generate]
    formats: [{type: bedrock}]
    targets: [{name: a, provider: b, config: {type: bedrock, region: us-east-1}}]`,
			false, 0, 4,
		},
	} {
		t.Run(name, func(t *testing.T) {
			src := []byte("models:" + tc.model + bedrockProvider)
			options := testOptions
			if tc.belowGate {
				options.MinRuntimeVersion = "2.3"
			}
			result, err := Convert(src, options)
			require.NoError(t, err)
			doc := result.Output
			var mantle []ConversionIssue
			for _, issue := range result.Issues {
				if strings.Contains(issue.Reason, "mantle endpoint type is not supported with the bedrock format") {
					require.Equal(t, Warning, issue.Severity)
					mantle = append(mantle, issue)
				}
			}
			require.Len(t, mantle, tc.warnings)
			if tc.routes == 0 {
				requireIssue(t, result.Issues, Error, MissingRequiredConfigField, kindModel, "m", "targets")
			}

			docYaml, err := doc.ToYAML()
			require.NoError(t, err)
			require.NoError(t, yaml.Unmarshal(docYaml, &doc), "parse output")
			// A model whose targets are all omitted emits no routes. A
			// surviving bedrock-format target reaches four routes: Converse,
			// InvokeModel, /chat/completions, and /v1/messages.
			routes := 0
			for _, svc := range doc.Services {
				routes += len(svc.Routes)
			}
			require.Equal(t, tc.routes, routes)
		})
	}
}

// TestRealtimeRouteSkipsRateLimitingAdvanced pins the AG-2355 fix. The data
// plane rejects the whole config when ai-rate-limiting-advanced has ws or wss.
func TestRealtimeRouteSkipsRateLimitingAdvanced(t *testing.T) {
	src := []byte(`models:
  - name: azure-everything
    capabilities: ["*"]
    formats: [{type: openai}]
    config: {route: {paths: [/ai], protocols: [https, wss]}}
    policies: [token-limit]
    targets:
      - name: gpt-5-4
        provider: azure-prod
        config: {type: azure, azure_deployment_id: gpt-5-4, azure_api_version: "2024-10-21"}
policies:
  - type: ai-rate-limiting-advanced
    name: token-limit
    config:
      strategy: local
      policies:
        - match: [{type: provider, values: [azure-prod]}]
          limits: [{limit: 1000, window_size: 60, tokens_count_strategy: total_tokens}]
model_providers:
  - name: azure-prod
    type: azure
    config:
      instance: kong-e2e
      auth: {type: basic, headers: [{name: api-key, value: key}]}
`)
	result, err := Convert(src, testOptions)
	require.NoError(t, err)

	issue := requireIssue(t, result.Issues, Warning, ConfigFieldDropped, kindModel, "azure-everything", "policies[0]")
	require.Contains(t, issue.Reason,
		`plugin "ai-rate-limiting-advanced", which does not support the ws and wss protocols`)
	require.Contains(t, issue.Reason, `"openai-realtime"`)

	for _, p := range pluginsOnRoute(result.Output, "openai-realtime") {
		require.NotEqual(t, "ai-rate-limiting-advanced", p.Name, "the realtime route keeps no rate limit plugin")
	}
	var chatNames []string
	for _, p := range pluginsOnRoute(result.Output, "openai-chat") {
		chatNames = append(chatNames, p.Name)
		require.Empty(t, p.Protocols, "plugin %q on the HTTP route", p.Name)
	}
	require.Contains(t, chatNames, "ai-rate-limiting-advanced", "the HTTP route keeps the policy")
}
