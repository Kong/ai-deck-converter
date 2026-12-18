package revert

import (
	"testing"

	"github.com/Kong/ai-deck-converter/convert"
	"github.com/Kong/ai-deck-converter/internal/aigw"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func roundTripSource(t *testing.T, src string) string {
	t.Helper()
	result, err := convert.Convert([]byte(src), convert.Options{MinRuntimeVersion: "2.5"})
	require.NoError(t, err)
	require.Empty(t, result.Issues)
	deck, err := result.Output.ToYAML()
	require.NoError(t, err)
	out, warnings, err := Revert(deck, Options{})
	require.NoError(t, err)
	require.Empty(t, warnings)
	return string(out)
}

func TestRevertRouteWithDifferentMatchersKeepsLaterInline(t *testing.T) {
	src := `_format_version: "3.0"
services:
  - name: a
    url: https://a.example.com
    routes:
      - name: shared
        paths: [/a]
        tags: ["ai-gateway-route:r", keep]
  - name: b
    url: https://b.example.com
    routes:
      - name: shared-b
        paths: [/b]
        tags: ["ai-gateway-route:r"]
`
	out, warnings, err := Revert([]byte(src), Options{})
	require.NoError(t, err)
	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], `route "r"`)

	var doc aigw.Document
	require.NoError(t, yaml.Unmarshal(out, &doc))
	require.Len(t, doc.Routes, 1)
	require.Equal(t, "r", doc.Routes[0].Name)
	require.Equal(t, []string{"/a"}, doc.Routes[0].Config.Paths)
	require.Equal(t, []string{"keep"}, doc.Routes[0].Config.Tags)
}

func TestRevertRouteNameWithDashKeepsEndpoint(t *testing.T) {
	src := `
routes:
  - name: public-llm
    config: {paths: [/ai]}
model_providers: [{name: openai, type: openai}]
models:
  - name: m
    capabilities: [generate]
    targets: [{name: gpt-5, provider: openai}]
    config: {route: {ref: public-llm}}
`
	out := roundTripSource(t, src)
	require.Contains(t, out, "ref: public-llm")
	require.Contains(t, out, "- generate")
	require.NotContains(t, out, "llm/v1/completions")
}

func TestRevertRoutePoliciesComeFromFirstKongRoute(t *testing.T) {
	src := `_format_version: "3.0"
services:
  - name: a
    url: https://a.example.com
    routes:
      - name: first
        paths: [/a]
        tags: ["ai-gateway-route:r"]
        plugins:
          - name: rate-limiting
            config: {minute: 10}
            tags: ["ai-gateway-route-policy:r"]
      - name: second
        paths: [/a]
        tags: ["ai-gateway-route:r"]
        plugins:
          - name: rate-limiting
            config: {minute: 99}
            tags: ["ai-gateway-route-policy:r"]
plugins:
  - name: request-size-limiting
    route: first
    config: {allowed_payload_size: 4}
    tags: ["ai-gateway-route-policy:r"]
`
	out, warnings, err := Revert([]byte(src), Options{})
	require.NoError(t, err)
	require.Empty(t, warnings)

	var doc aigw.Document
	require.NoError(t, yaml.Unmarshal(out, &doc))
	require.Len(t, doc.Routes, 1)
	require.Len(t, doc.Routes[0].Policies, 2)
	require.Len(t, doc.Policies, 2)
	require.Equal(t, 10, doc.Policies[0].Config["minute"])
	require.Equal(t, "request-size-limiting", doc.Policies[1].Type)
}

func TestRevertRouteAuthStrategiesLiftToRoute(t *testing.T) {
	src := `_format_version: "3.0"
services:
  - name: a
    url: https://a.example.com
    routes:
      - name: first
        paths: [/a]
        tags: ["ai-gateway-route:r"]
        plugins:
          - name: key-auth
            config: {key_names: [x-api-key], anonymous: anonymous}
            tags: ["ai-gateway-route-policy:r"]
          - name: rate-limiting
            config: {minute: 10}
            tags: ["ai-gateway-route-policy:r"]
`
	out, _, err := Revert([]byte(src), Options{})
	require.NoError(t, err)

	var doc aigw.Document
	require.NoError(t, yaml.Unmarshal(out, &doc))
	require.Len(t, doc.Routes, 1)
	require.Len(t, doc.Routes[0].Access.AuthStrategies, 1)
	require.Len(t, doc.Routes[0].Policies, 1)
	require.Len(t, doc.AuthStrategies, 1)
	require.Equal(t, doc.AuthStrategies[0].Name, doc.Routes[0].Access.AuthStrategies[0])
	require.Equal(t, "key-auth", doc.AuthStrategies[0].Type)
	require.NotContains(t, doc.AuthStrategies[0].Config, "anonymous")
}

func TestRevertRouteAuthStrategiesSharedByTwoKongRoutesAreOneStrategy(t *testing.T) {
	src := `_format_version: "3.0"
services:
  - name: a
    url: https://a.example.com
    routes:
      - name: first
        paths: [/a]
        tags: ["ai-gateway-route:r"]
        plugins:
          - name: key-auth
            config: {key_names: [x-api-key]}
            tags: ["ai-gateway-route-policy:r"]
      - name: second
        paths: [/a]
        tags: ["ai-gateway-route:r"]
        plugins:
          - name: key-auth
            config: {key_names: [x-api-key]}
            tags: ["ai-gateway-route-policy:r"]
`
	out, _, err := Revert([]byte(src), Options{})
	require.NoError(t, err)

	var doc aigw.Document
	require.NoError(t, yaml.Unmarshal(out, &doc))
	require.Len(t, doc.Routes[0].Access.AuthStrategies, 1)
	require.Len(t, doc.AuthStrategies, 1)
}
