package revert

import (
	"strings"
	"testing"

	"github.com/Kong/ai-deck-converter/convert"
	"github.com/Kong/ai-deck-converter/internal/aigw"
	"github.com/Kong/ai-deck-converter/internal/aimap"
	"github.com/Kong/ai-deck-converter/internal/kong"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestBasePathRecovery(t *testing.T) {
	cases := []struct {
		section, capability, path, wantBase string
		wantOK                              bool
	}{
		{"openai", "generate", "/ai/chat/completions", "/ai", true},
		{"openai", "generate", "/custom/base/chat/completions", "/custom/base", true},
		{"bedrock", "generate", "~/ai/model/(?<model_name>[^/]+)/converse(?:-stream)?", "/ai", true},
		{
			"gemini", "rerank",
			"~/llm/v1/projects/(?<project_id>[^/]+)/locations/(?<location_id>[^/]+)/rankingConfigs/" +
				"(?<config_name>[^:/]+):rank",
			"/llm", true,
		},
		{"openai", "generate", "/ai/embeddings", "", false},
		{"bedrock", "generate", "/ai/chat/completions", "", false}, // regex spec, literal path
	}
	for _, tc := range cases {
		spec, ok := aimap.LookupEndpoint(tc.section, tc.capability)
		require.Truef(t, ok, "missing endpoint spec for %s/%s", tc.section, tc.capability)
		base, ok := basePathFor(tc.path, spec)
		require.Equalf(t, tc.wantOK, ok, "basePathFor(%q, %s/%s) ok", tc.path, tc.section, tc.capability)
		require.Equalf(t, tc.wantBase, base, "basePathFor(%q, %s/%s) base", tc.path, tc.section, tc.capability)
	}
}

func TestResolveEndpointDisambiguation(t *testing.T) {
	// bedrock invoke serves four capabilities with the same route label and
	// path; the target's route_type + genai_category pick the right one.
	m, ok := resolveEndpoint("bedrock", "image/v1/images/generations", "image/generation",
		"bedrock-invoke", "~/ai/model/(?<model_name>[^/]+)/invoke(?:-with-response-stream)?")
	require.True(t, ok, "bedrock invoke image ok")
	require.Equal(t, "image", m.capability, "bedrock invoke image capability")
	// bedrock generate/agentic/rerank/audio-speech all share route_type
	// llm/v1/chat; the route name (RouteLabel) disambiguates.
	m, ok = resolveEndpoint("bedrock", "llm/v1/chat", "text/generation",
		"bedrock-invoke", "~/ai/model/(?<model_name>[^/]+)/invoke(?:-with-response-stream)?")
	require.True(t, ok, "bedrock invoke audio ok")
	require.Equal(t, "audio/speech", m.capability, "bedrock invoke audio-speech capability")
	// generate's secondary (invoke) spec is a candidate here too, but it's
	// indistinguishable from audio/speech's primary spec on every signal this
	// call provides (same route_type, RouteLabel, and genai_category), so the
	// alphabetical tie-break still lands on audio/speech — the documented
	// caveat for a model that declares both capabilities (see
	// convert/testdata/58_bedrock_generate_and_speech).
	//
	// bedrock-converse is unambiguous: only generate's primary spec carries
	// that RouteLabel, so the invoke-labeled candidates (generate's secondary
	// and audio/speech's primary) are narrowed out by route name.
	m, ok = resolveEndpoint("bedrock", "llm/v1/chat", "text/generation",
		"bedrock-converse", "~/ai/model/(?<model_name>[^/]+)/converse(?:-stream)?")
	require.True(t, ok, "bedrock converse generate ok")
	require.Equal(t, "generate", m.capability, "bedrock converse generate capability")
	// Video resolves from its route type, on the async-invoke route.
	m, ok = resolveEndpoint("bedrock", "video/v1/videos/generations", "video/generation",
		"bedrock-async-invoke", "/ai/async-invoke")
	require.True(t, ok, "bedrock async-invoke video ok")
	require.Equal(t, "video", m.capability, "bedrock async-invoke video capability")
	// A route_type the section's table doesn't use still resolves via the
	// route name / path shape.
	m, ok = resolveEndpoint("anthropic", "llm/v1/completions", "", "anthropic-messages", "/ai/v1/messages")
	require.True(t, ok, "anthropic generic generate ok")
	require.Equal(t, "generate", m.capability, "anthropic generic generate capability")
}

func TestDeriveModelName(t *testing.T) {
	cases := map[string]string{
		"@openai/gpt-5.2":  "gpt-5-2",
		"@gemini/gem.1":    "gem-1",
		"plain-alias":      "plain-alias",
		"with/slash.alias": "with-slash-alias",
	}
	for alias, want := range cases {
		got := deriveModelName(alias)
		require.Equalf(t, want, got, "deriveModelName(%q)", alias)
	}
}

func TestRevertAgentAuthStrategyPlugin(t *testing.T) {
	src := []byte(`
_format_version: "3.0"
services:
  - name: protected-agent
    url: https://example.test
    routes:
      - name: protected-agent-route
        paths: [/protected-agent]
        plugins:
          - name: key-auth
            config:
              anonymous: anonymous
              key_names: [apikey]
          - name: acl
            config:
              allow: [allowed-group]
              include_consumer_groups: true
`)

	out, _, err := Revert(src, Options{})
	require.NoError(t, err)
	require.Contains(t, string(out), "auth_strategies:\n        - key-auth-1")
	require.Contains(t, string(out), "- key-auth-1")
	require.Contains(t, string(out), "auth_strategies:\n  - type: key-auth")
	require.NotContains(t, string(out), "policies:\n")
}

func TestProviderDedupAndNaming(t *testing.T) {
	in := []byte(`
_format_version: "3.0"
services:
  - name: gw
    url: http://gw.invalid
    routes:
      - name: openai-chat
        paths: [/ai/chat/completions]
        plugins:
          - name: ai-proxy-advanced
            config:
              llm_format: openai
              targets:
                - route_type: llm/v1/chat
                  auth: {header_name: Authorization, header_value: '{vault://env/key}'}
                  model: {provider: openai, name: gpt-4o, model_alias: '@a/one'}
                - route_type: llm/v1/chat
                  auth: {header_name: Authorization, header_value: '{vault://env/key}'}
                  model: {provider: openai, name: gpt-4o-mini, model_alias: '@a/two'}
                - route_type: llm/v1/chat
                  auth: {header_name: Authorization, header_value: '{vault://other/key}'}
                  model: {provider: openai, name: gpt-3.5, model_alias: '@a/three'}
`)
	doc, warnings, err := revertYAML(t, in, Options{})
	require.NoErrorf(t, err, "revert (warnings: %v)", warnings)
	require.Lenf(t, doc.ModelProviders, 2, "identical auth must dedupe: %+v", doc.ModelProviders)
	require.Equal(t, "openai-env", doc.ModelProviders[0].Name, "first provider name")
	require.Equal(t, "openai-other", doc.ModelProviders[1].Name, "second provider name")
}

func TestLegacyConfigWithoutAIModels(t *testing.T) {
	// Older gateways predate the ai-models entity and the ai-model-selector
	// plugin. When the document declares no ai-models entries at all, the
	// naming fallbacks (derive from alias, route name) run without warning —
	// and strict mode must succeed.
	in := []byte(`
_format_version: "3.0"
services:
  - name: gw
    url: http://gw.invalid
    routes:
      - name: openai-chat
        paths: [/ai/chat/completions]
        plugins:
          - name: ai-proxy-advanced
            config:
              llm_format: openai
              targets:
                - route_type: llm/v1/chat
                  model: {provider: openai, name: gpt-4o, model_alias: '@openai/gpt-4o'}
      - name: openai-embeddings
        paths: [/ai/embeddings]
        plugins:
          - name: ai-proxy-advanced
            config:
              llm_format: openai
              targets:
                - route_type: llm/v1/embeddings
                  model: {provider: openai, name: text-embedding-3-large}
`)
	doc, warnings, err := revertYAML(t, in, Options{Strict: true})
	require.NoErrorf(t, err, "strict revert (warnings: %v)", warnings)
	require.Empty(t, warnings, "want no warnings for a legacy config with no ai-models")
	require.Lenf(t, doc.Models, 2, "models = %+v", doc.Models)
	require.Equal(t, "gpt-4o", doc.Models[0].Name, "first model name (derived from alias)")
	require.Equal(t, "openai-embeddings", doc.Models[1].Name, "second model name (route name)")
}

func TestAliaslessTargetsCanUseAIModelsNameOnly(t *testing.T) {
	in := []byte(`
_format_version: "3.0"
services:
  - name: gw
    url: http://gw.invalid
    routes:
      - name: openai-chat
        paths: [/ai/chat/completions]
        plugins:
          - name: ai-proxy-advanced
            config:
              llm_format: openai
              targets:
                - route_type: llm/v1/chat
                  model: {provider: openai, name: gpt-4o}
ai_models:
  - name: m1
    alias: m1
`)
	doc, warnings, err := revertYAML(t, in, Options{Strict: true})
	require.NoErrorf(t, err, "strict revert (warnings: %v)", warnings)
	require.Empty(t, warnings, "want no warnings for aliasless targets that rely on ai-models for naming only")
	require.Len(t, doc.Models, 1, "models = %+v", doc.Models)
	require.Equal(t, "m1", doc.Models[0].Name, "model name should come from ai-models")
	require.Empty(t, doc.Models[0].Config.Route.Model.Values,
		"synthetic ai-models alias should not be restored into model.alias")
}

func TestMCPLabelsPreferPluginTagsWithServiceFallback(t *testing.T) {
	in := []byte(`
_format_version: "3.0"
services:
  - name: team-a
    url: https://team-a.internal.example.com/mcp
    tags: [legacy:service]
    routes:
      - name: team-a-route
        paths: [/mcp/team-a]
        plugins:
          - name: ai-mcp-proxy
            tags: [team:a]
            config:
              mode: conversion-only
              tools:
                - name: team-a-get-report
                  description: Get a report
                  method: GET
                  path: /report
  - name: aggregate
    host: localhost
    routes:
      - name: aggregate-route
        paths: [/mcp/aggregate]
        plugins:
          - name: ai-mcp-proxy
            config:
              mode: listener
              server:
                tag: aigw610:tools
  - name: fallback
    url: https://fallback.internal.example.com/mcp
    tags: [fallback:service]
    routes:
      - name: fallback-route
        paths: [/mcp/fallback]
        plugins:
          - name: ai-mcp-proxy
            config:
              mode: conversion-only
              tools:
                - name: fallback-tool
                  description: Fallback tool
                  method: GET
                  path: /fallback
`)

	doc, warnings, err := revertYAML(t, in, Options{Strict: true})
	require.NoErrorf(t, err, "strict revert (warnings: %v)", warnings)
	require.Empty(t, warnings, "want no warnings")
	require.Len(t, doc.MCPServers, 3, "mcp servers = %+v", doc.MCPServers)

	byName := map[string]aigw.MCPServer{}
	for _, server := range doc.MCPServers {
		byName[server.Name] = server
	}

	require.Equal(t, aigw.Labels{"team": "a"}, byName["team-a"].Labels, "plugin tags should win")
	require.Equal(t, aigw.Labels{"fallback": "service"},
		byName["fallback"].Labels, "service tags should remain the fallback")
	require.Equal(t, "aigw610:tools", byName["aggregate"].Config.Server["tag"],
		"listener server.tag is carried through as-is")
}

// TestRevertMCPListenerReconstructsSources asserts that the listener/source
// relationship the forward converter encodes as tags is lifted back into the
// listener's config.sources: the bucket tag on each source plugin selects it
// into the listener's sources and is stripped from the source's labels.
func TestRevertMCPListenerReconstructsSources(t *testing.T) {
	in := []byte(`
_format_version: "3.0"
services:
  - name: team-a
    host: localhost
    routes:
      - name: team-a-route
        paths: [/mcp/team-a]
        plugins:
          - name: ai-mcp-proxy
            tags: [mcp-listener:aggregate-id, env:prod]
            config:
              mode: conversion-only
              tools:
                - {name: team-a-report, description: Get a report, method: GET, path: /report}
  - name: team-b
    host: localhost
    routes:
      - name: team-b-route
        paths: [/mcp/team-b]
        plugins:
          - name: ai-mcp-proxy
            tags: [mcp-listener:aggregate-id]
            config:
              mode: conversion-only
              tools:
                - {name: team-b-report, description: Get a report, method: GET, path: /report}
  - name: aggregate
    host: localhost
    routes:
      - name: aggregate-route
        paths: [/mcp/aggregate]
        plugins:
          - name: ai-mcp-proxy
            config:
              mode: listener
              server:
                tag: mcp-listener:aggregate-id
`)

	doc, warnings, err := revertYAML(t, in, Options{Strict: true})
	require.NoErrorf(t, err, "strict revert (warnings: %v)", warnings)
	require.Empty(t, warnings, "want no warnings")

	byName := map[string]aigw.MCPServer{}
	for _, server := range doc.MCPServers {
		byName[server.Name] = server
	}

	require.Equal(t, []string{"team-a", "team-b"}, byName["aggregate"].Config.Sources,
		"listener sources reconstructed from bucket tags, sorted")
	require.Equal(t, aigw.Labels{"env": "prod"}, byName["team-a"].Labels,
		"bucket tag stripped from source labels, genuine labels kept")
	require.Empty(t, byName["team-b"].Labels, "bucket-only tags leave no labels")
	require.Empty(t, byName["team-a"].Config.Sources, "sources are populated only on listeners")
}

func TestMismatchedAliasStillWarns(t *testing.T) {
	// When ai-models entries exist but a target alias matches none of them,
	// that is a genuine inconsistency and keeps its warning.
	in := []byte(`
_format_version: "3.0"
services:
  - name: gw
    url: http://gw.invalid
    routes:
      - name: openai-chat
        paths: [/ai/chat/completions]
        plugins:
          - name: ai-proxy-advanced
            config:
              llm_format: openai
              targets:
                - route_type: llm/v1/chat
                  model: {provider: openai, name: gpt-4o, model_alias: '@openai/gpt-4o'}
ai_models:
  - name: other-model
    alias: '@openai/other'
`)
	_, warnings, err := revertYAML(t, in, Options{})
	require.NoError(t, err, "revert")
	require.Contains(t, strings.Join(warnings, "\n"), "no ai-models entry for alias",
		"want a no-ai-models-entry-for-alias warning")
}

func TestStrictModeMakesDropsFatal(t *testing.T) {
	in := []byte(`
_format_version: "3.0"
services:
  - name: orphan
    url: http://nowhere.invalid
`)
	_, warnings, err := revertYAML(t, in, Options{})
	require.NoError(t, err, "non-strict")
	require.Len(t, warnings, 1, "non-strict: want 1 warning")

	_, _, err = revertYAML(t, in, Options{Strict: true})
	require.Error(t, err, "strict: want a no-routes error")
	require.Contains(t, err.Error(), "no routes", "strict: want a no-routes error")
}

// A gateway dump fills every schema default of the gemini options block,
// including the 2.4 service key. Revert lifts the whole gemini block into
// gcp_environment. Convert lowers the unknown service key to model.options
// top level, where the live plugin schema rejects it as an unknown field.
func TestRevertRoundTripKeepsGeminiServiceInSchema(t *testing.T) {
	in := []byte(`
_format_version: "3.0"
services:
  - name: ai-gateway
    url: http://ai-gateway.upstream.local
    routes:
      - name: gemini-generate
        paths:
          - ~/ai/v1beta/models/(?<model_name>[^:/]+):generateContent
        methods: [GET, POST]
        plugins:
          - name: ai-proxy-advanced
            config:
              llm_format: gemini
              targets:
                - model:
                    name: gemini-2.5-pro
                    provider: gemini
                    options:
                      gemini:
                        service: legacy
                        api_endpoint: null
                        endpoint_id: null
                        location_id: us-central1
                        project_id: kong-gemini-project
                  route_type: llm/v1/chat
`)
	doc, warnings, err := revertYAML(t, in, Options{})
	require.NoErrorf(t, err, "revert (warnings: %v)", warnings)
	require.Empty(t, warnings, "want no warnings")
	require.Len(t, doc.Models, 1)

	env, ok := doc.Models[0].TargetModels[0].Config.Options["gcp_environment"].(map[string]any)
	require.True(t, ok, "gcp_environment = %#v", doc.Models[0].TargetModels[0].Config.Options)
	require.Equal(t, "us-central1", env["location_id"], "location_id lifts")
	require.Equal(t, "kong-gemini-project", env["project_id"], "project_id lifts")

	out, err := yaml.Marshal(doc)
	require.NoError(t, err, "re-encode reverted document")
	result, err := convert.Convert(out, latestConvertOptions)
	require.NoError(t, err, "re-convert")
	require.Empty(t, result.Issues, "re-convert issues for input:\n%s", out)
	seen := false
	assertTargetsInSchema := func(plugins []kong.Plugin) {
		for _, p := range plugins {
			if p.Name != "ai-proxy-advanced" {
				continue
			}
			for _, raw := range pluginTargets(p) {
				target, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				options := getMap(getMap(target, "model"), "options")
				require.NotContainsf(t, options, "service",
					"target options = %#v; the live schema rejects model.options.service", options)
				seen = true
			}
		}
	}
	assertTargetsInSchema(result.Output.Plugins)
	for _, svc := range result.Output.Services {
		assertTargetsInSchema(svc.Plugins)
		for _, rt := range svc.Routes {
			assertTargetsInSchema(rt.Plugins)
		}
	}
	require.True(t, seen, "the re-converted document must hold an ai-proxy-advanced target")
}

// pluginTargets reads config.targets, which convert stores as a typed slice.
func pluginTargets(p kong.Plugin) []any {
	switch v := p.Config["targets"].(type) {
	case []any:
		return v
	case []map[string]any:
		out := make([]any, len(v))
		for i, t := range v {
			out[i] = t
		}
		return out
	}
	return nil
}

func TestUnresolvableCapabilityDefaultsToGenerate(t *testing.T) {
	in := []byte(`
_format_version: "3.0"
services:
  - name: gw
    url: http://gw.invalid
    routes:
      - name: weird
        paths: [/something/else]
        plugins:
          - name: ai-proxy-advanced
            config:
              llm_format: mistral
              targets:
                - route_type: llm/v1/chat
                  model: {provider: mistral, name: mistral-large, model_alias: '@m/large'}
`)
	doc, warnings, err := revertYAML(t, in, Options{})
	require.NoError(t, err, "revert")
	require.Lenf(t, doc.Models, 1, "models = %+v; want one model", doc.Models)
	require.Equalf(t, []string{"generate"}, doc.Models[0].Capabilities,
		"models = %+v; want capability generate", doc.Models)
	require.Contains(t, strings.Join(warnings, "\n"), "defaulting to generate",
		"want a defaulting-to-generate warning")
}

// A key-auth plugin on an MCP route pairs with a token-vault auth record that
// names its inbound credential. The plugin default Authorization Bearer does
// not match key-auth. Revert warns when the record names none.
func TestMCPTokenVaultInboundKeyAuthWarning(t *testing.T) {
	in := []byte(`
_format_version: "3.0"
services:
  - name: vaulted
    host: localhost
    routes:
      - name: vaulted-route
        paths: [/mcp/vaulted]
        plugins:
          - name: key-auth
            config: {key_names: [apikey]}
          - name: ai-mcp-proxy
            config:
              mode: listener
              auth:
                provider: token_vault
                token_vault:
                  provider: outbound-api
`)
	_, warnings, err := revertYAML(t, in, Options{})
	require.NoError(t, err, "revert")
	require.Contains(t, strings.Join(warnings, "\n"), "token-vault auth record has no credential.inbound")

	// The same config with an explicit inbound carries no warning.
	withInbound := []byte(strings.Replace(string(in),
		"provider: outbound-api",
		"provider: outbound-api\n"+
			"                  credential:\n"+
			"                    inbound: {location: header, name: apikey, prefix: \"\"}",
		1))
	_, warnings, err = revertYAML(t, withInbound, Options{})
	require.NoError(t, err, "revert with inbound")
	require.Empty(t, warnings, "warnings with explicit inbound")

	// No key-auth plugin: the default inbound matches a bearer caller.
	noKeyAuth := []byte(strings.Replace(string(in),
		"          - name: key-auth\n"+
			"            config: {key_names: [apikey]}\n", "", 1))
	_, warnings, err = revertYAML(t, noKeyAuth, Options{})
	require.NoError(t, err, "revert without key-auth")
	require.Empty(t, warnings, "warnings without key-auth")

	// A key-auth plugin that reads no header key has no derivable inbound.
	// Convert warns for that shape itself, and revert stays silent there.
	bodyKey := []byte(strings.Replace(string(in),
		"config: {key_names: [apikey]}",
		"config: {key_in_header: false, key_in_body: true}", 1))
	_, warnings, err = revertYAML(t, bodyKey, Options{})
	require.NoError(t, err, "revert with body-only key")
	require.Empty(t, warnings, "warnings with body-only key")
}

// A key-auth plugin on a model route pairs with a token-vault-exchange plugin
// that names its inbound credential. The plugin default Authorization Bearer
// does not match key-auth. Revert warns when the plugin names none.
func TestModelTokenVaultExchangeInboundKeyAuthWarning(t *testing.T) {
	in := []byte(`
_format_version: "3.0"
services:
  - name: ai-gateway
    host: localhost
    routes:
      - name: claude-route
        paths: [/ai/claude]
        plugins:
          - name: key-auth
            config: {key_names: [apikey]}
          - name: token-vault-exchange
            config:
              directory: my-directory
              provider: anthropic
              storage: {backend: konnect}
          - name: ai-proxy-advanced
            config:
              llm_format: anthropic
              targets:
                - description: claude-sonnet
                  model:
                    model_alias: claude
                    name: claude-sonnet
                    options: {anthropic_version: "2023-06-01"}
                  route_type: llm/v1/chat
`)
	_, warnings, err := revertYAML(t, in, Options{})
	require.NoError(t, err, "revert")
	require.Contains(t, strings.Join(warnings, "\n"),
		"token-vault-exchange plugin has no credential.inbound")

	// An empty inbound block counts as unset: the exchange
	// would keep the default, so the warning fires for it too.
	emptyInbound := []byte(strings.Replace(string(in),
		"storage: {backend: konnect}",
		"storage: {backend: konnect}\n"+
			"              credential:\n"+
			"                inbound: {}",
		1))
	_, warnings, err = revertYAML(t, emptyInbound, Options{})
	require.NoError(t, err, "revert with an empty inbound block")
	require.Contains(t, strings.Join(warnings, "\n"),
		"token-vault-exchange plugin has no credential.inbound")

	// The same config with an explicit inbound carries no warning.
	withInbound := []byte(strings.Replace(string(in),
		"storage: {backend: konnect}",
		"storage: {backend: konnect}\n"+
			"              credential:\n"+
			"                inbound: {location: header, name: apikey, prefix: \"\"}",
		1))
	_, warnings, err = revertYAML(t, withInbound, Options{})
	require.NoError(t, err, "revert with inbound")
	require.Empty(t, warnings, "warnings with explicit inbound")

	// No key-auth plugin: the default inbound matches a bearer caller.
	noKeyAuth := []byte(strings.Replace(string(in),
		"          - name: key-auth\n"+
			"            config: {key_names: [apikey]}\n", "", 1))
	_, warnings, err = revertYAML(t, noKeyAuth, Options{})
	require.NoError(t, err, "revert without key-auth")
	require.Empty(t, warnings, "warnings without key-auth")

	// A key-auth plugin that reads no header key has no derivable inbound.
	// Convert warns for that shape itself, and revert stays silent there.
	bodyKey := []byte(strings.Replace(string(in),
		"config: {key_names: [apikey]}",
		"config: {key_in_header: false, key_in_body: true}", 1))
	_, warnings, err = revertYAML(t, bodyKey, Options{})
	require.NoError(t, err, "revert with body-only key")
	require.Empty(t, warnings, "warnings with body-only key")
}

// A route may carry one token-vault-exchange plugin per model, each scoped by
// its model FK. Revert warns per plugin that names no inbound and names the
// model the plugin serves; a plugin with an explicit inbound stays silent.
func TestModelTokenVaultExchangeInboundPerPluginWarning(t *testing.T) {
	in := []byte(`
_format_version: "3.0"
services:
  - name: ai-gateway
    host: localhost
    routes:
      - name: claude-route
        paths: [/ai/claude]
        plugins:
          - name: key-auth
            config: {key_names: [apikey]}
          - name: token-vault-exchange
            model: claude
            config:
              directory: my-directory
              provider: anthropic
              storage: {backend: konnect}
          - name: token-vault-exchange
            model: claude-two
            config:
              directory: my-directory
              provider: anthropic
              storage: {backend: konnect}
              credential:
                inbound: {location: header, name: apikey, prefix: ""}
          - name: ai-proxy-advanced
            model: claude
            config:
              llm_format: anthropic
              targets:
                - description: claude-sonnet
                  model:
                    model_alias: claude
                    name: claude-sonnet
                    options: {anthropic_version: "2023-06-01"}
                  route_type: llm/v1/chat
          - name: ai-proxy-advanced
            model: claude-two
            config:
              llm_format: anthropic
              targets:
                - description: claude-haiku
                  model:
                    model_alias: claude-two
                    name: claude-haiku
                    options: {anthropic_version: "2023-06-01"}
                  route_type: llm/v1/chat
`)
	_, warnings, err := revertYAML(t, in, Options{})
	require.NoError(t, err, "revert")
	joined := strings.Join(warnings, "\n")
	require.Len(t, warnings, 1, "only the plugin without an inbound warns: %v", warnings)
	require.Contains(t, joined, `model "claude"`, "the warning names the model")
	require.NotContains(t, joined, `model "claude-two"`, "the explicit plugin stays silent")
}

// The AI Gateway API does not accept rate_limiting on a listener.
// Revert drops it to keep the output valid for convert.
func TestMCPRateLimitingDroppedOnListener(t *testing.T) {
	in := []byte(`
_format_version: "3.0"
services:
  - name: limited-listener
    host: localhost
    routes:
      - name: limited-listener-route
        paths: [/mcp/listener]
        plugins:
          - name: ai-mcp-proxy
            config:
              mode: listener
              rate_limiting:
                limits:
                  - {method: tools/call, limit: 100, window_size: 60}
`)
	doc, warnings, err := revertYAML(t, in, Options{})
	require.NoError(t, err, "revert")
	require.Len(t, doc.MCPServers, 1)
	require.Nil(t, doc.MCPServers[0].RateLimiting)
	require.Contains(t, strings.Join(warnings, "\n"), `rate_limiting is not valid on type "listener"`)
}

// revertYAML is a test helper that runs Revert and re-parses the output into
// an aigw document for structural assertions.
func revertYAML(t *testing.T, in []byte, opts Options) (*aigw.Document, []string, error) {
	t.Helper()
	out, warnings, err := Revert(in, opts)
	if err != nil {
		return nil, warnings, err
	}
	doc, err := aigw.Parse(out)
	require.NoErrorf(t, err, "re-parse output:\n%s", out)
	return doc, warnings, nil
}

func TestRevertWarnsTopLevelPluginOnTopLevelRoute(t *testing.T) {
	in := []byte(`_format_version: "3.0"
routes:
  - name: plain
    paths: [/plain]
  - name: budget-status
    paths: ["~/v1/account/budgets/?$"]
plugins:
  - name: rate-limiting
    route: plain
    config: {minute: 5}
  - name: ai-budget-status
    route: budget-status
`)
	doc, warnings, err := revertYAML(t, in, Options{})
	require.NoError(t, err, "revert")
	require.NotNil(t, doc.BudgetStatus)
	joined := strings.Join(warnings, "\n")
	require.Contains(t, joined, `plugins scoped to unknown route "plain"; dropped`)
	require.NotContains(t, joined, `"budget-status"`)
}

func TestRevertWarnsDroppedBudgetStatusPlugin(t *testing.T) {
	in := []byte(`_format_version: "3.0"
services:
  - name: budget-status
    url: http://budget-status.upstream.local
    routes:
      - name: budget-status
        paths: ["~/v1/account/budgets/?$"]
        plugins:
          - name: key-auth
            config: {key_names: [x-api-key]}
          - name: rate-limiting
            config: {minute: 5}
          - name: ai-budget-status
`)
	doc, warnings, err := revertYAML(t, in, Options{})
	require.NoError(t, err, "revert")
	require.NotNil(t, doc.BudgetStatus)
	require.Equal(t,
		[]string{`route "budget-status": plugin "rate-limiting" dropped from the budget status route`},
		warnings)

	_, _, err = Revert(in, Options{Strict: true})
	require.Error(t, err, "strict revert")
}
