package revert

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Kong/ai-deck-converter/convert"
	"github.com/Kong/ai-deck-converter/internal/aimap"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const noStrategyTokenVault = "revert does not lift auth strategy token_vault or the callback route"

const noExchange = "revert does not lift token-vault-exchange or the callback route"

const routePolicies = "revert does not lift route policies. It makes a policy of each model"

const routePolicyDropped = "the converter drops a route policy that an entity policy replaces, so revert cannot lift it"

const routePolicyNames = "revert names a policy after its type, so the warning that names the route policy differs"

const sameRouteAlias = "revert merges plugins that share a route and an ai-models entry"

// roundTripSkip lists forward golden cases whose reverse direction is not (yet)
// implemented, so the round-trip gate skips them instead of failing. The
// forward golden itself is still asserted by convert's TestGolden.
var roundTripSkip = map[string]string{
	"92_model_provider_token_vault":                  noExchange,
	"126_model_provider_token_vault_key_auth":        "revert lifts the exchange as a policy, so convert does nothing",
	"93_auth_strategy_token_vault_non_oidc":          noStrategyTokenVault,
	"94_token_vault_all_plugins_dbless":              noExchange,
	"96_auth_strategy_token_vault_mcp_oauth2":        noStrategyTokenVault,
	"95_auth_strategy_token_vault":                   noStrategyTokenVault,
	"98_auth_strategy_token_vault_callback_only":     "revert does not lift strategy datastores or the callback route",
	"111_auth_strategy_token_vault_redirect_uri":     noStrategyTokenVault,
	"149_shared_api_model_body_size":                 "revert does not split type api models that share one route",
	"151_token_vault_realtime_websocket":             noExchange,
	"156_auth_strategy_token_vault_second_datastore": noStrategyTokenVault,
	"174_route_alias_conflict":                       sameRouteAlias,
	"175_route_name_is_alias":                        sameRouteAlias,
	"224_route_policy_overlap_api_passthrough_agent": routePolicyDropped,
	"227_route_policy_websocket":                     routePolicyNames,
	"221_route_policy_err_shared_api_model":          routePolicies,
}

// TestRoundTrip verifies that reverting the forward converter's output and
// converting it again reproduces the original decK config byte-for-byte, for
// every forward golden case. Source-only metadata (display_name, enabled, the
// original capability spellings) is lossy by design, but everything that
// reaches Kong must survive the round trip — and a clean trip must produce no
// warnings or issues.
func TestRoundTrip(t *testing.T) {
	dirs, err := filepath.Glob(filepath.Join("..", "convert", "testdata", "*"))
	require.NoError(t, err)
	for _, dir := range dirs {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		dir := dir
		t.Run(filepath.Base(dir), func(t *testing.T) {
			if reason, ok := roundTripSkip[filepath.Base(dir)]; ok {
				t.Skip(reason)
			}
			opts := loadForwardOptions(t, dir)
			if opts.OutputMode == "db-less" {
				t.Skip("db-less forward cases are not revertible decK fixtures")
			}

			deck1, err := os.ReadFile(filepath.Join(dir, "expected.yaml"))
			require.NoError(t, err, "read forward golden")

			aigwYAML, warnings, err := Revert(deck1, Options{})
			require.NoError(t, err, "revert")
			require.Empty(t, warnings, "unexpected revert warnings")

			result, err := convert.Convert(aigwYAML, opts.Options)
			require.NoError(t, err, "re-convert")
			require.Empty(t, unexpectedIssues(t, dir, result.Issues), "unexpected convert issues")
			deck2, err := result.Output.ToYAML()
			require.NoError(t, err, "encode re-converted document")

			require.Equalf(t, string(deck1), string(deck2),
				"round trip mismatch for %s\n--- intermediate aigw ---\n%s", dir, aigwYAML)
		})
	}
}

// unexpectedIssues returns the issues of a re-conversion that are not already
// in the forward golden's issues.yaml. A WARNING whose entities all stay in
// the output (nothing is omitted because of it) recurs identically when the
// round-tripped document is reconverted, so it is not a regression. This
// covers both a routing conflict (both entities stay) and a custom policy's
// priority warning (the policy stays model-scoped either way).
func unexpectedIssues(t *testing.T, dir string, issues []convert.ConversionIssue) []convert.ConversionIssue {
	t.Helper()
	var forward []convert.ConversionIssue
	data, err := os.ReadFile(filepath.Join(dir, "issues.yaml"))
	if !os.IsNotExist(err) {
		require.NoError(t, err, "read forward issues")
		require.NoError(t, yaml.Unmarshal(data, &forward), "parse forward issues")
	}
	wildcard := wildcardModels(t, dir)
	var out []convert.ConversionIssue
	for _, issue := range issues {
		known := issue.Severity == convert.Warning &&
			(slices.ContainsFunc(forward, func(f convert.ConversionIssue) bool { return reflect.DeepEqual(f, issue) }) ||
				wildcard[issue.Source.Name] && wildcardWarning(issue) ||
				slices.ContainsFunc(forward, func(f convert.ConversionIssue) bool { return samePrincipalsWarning(f, issue) }) ||
				slices.ContainsFunc(forward, func(f convert.ConversionIssue) bool { return sameCollisionWarning(f, issue) }))
		if !known {
			out = append(out, issue)
		}
	}
	return out
}

// wildcardFormat is one entry of a forward model's formats list.
type wildcardFormat struct {
	Type string `yaml:"type"`
}

// wildcardModels returns the names of the forward models with "*" in
// capabilities or formats. The reverter writes their explicit lists, so the
// re-conversion can warn where "*" gave no issue.
func wildcardModels(t *testing.T, dir string) map[string]bool {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "input.yaml"))
	require.NoError(t, err, "read forward input")
	var doc struct {
		Models []struct {
			Name         string           `yaml:"name"`
			Capabilities []string         `yaml:"capabilities"`
			Formats      []wildcardFormat `yaml:"formats"`
		} `yaml:"models"`
	}
	require.NoError(t, yaml.Unmarshal(data, &doc), "parse forward input")
	out := map[string]bool{}
	for _, m := range doc.Models {
		formatIsWildcard := slices.ContainsFunc(m.Formats, func(f wildcardFormat) bool { return f.Type == aimap.Wildcard })
		if slices.Contains(m.Capabilities, aimap.Wildcard) || formatIsWildcard {
			out[m.Name] = true
		}
	}
	return out
}

// wildcardWarning reports whether issue is one of the warnings that an
// explicit list gives where "*" gives none.
func wildcardWarning(issue convert.ConversionIssue) bool {
	fields := issue.Source.Fields
	if issue.Code == convert.RoutingConflict {
		return slices.Equal(fields, []string{"config.route"})
	}
	return issue.Code == convert.BehaviorMayDiffer && (slices.Equal(fields, []string{"targets"}) ||
		len(fields) == 2 && strings.HasPrefix(fields[0], "capabilities[") && strings.HasPrefix(fields[1], "targets["))
}

// quotedName matches a quoted name in an issue reason.
var quotedName = regexp.MustCompile(`"[^"]*"`)

// samePrincipalsWarning reports whether a and b are one budget status
// principals warning. Revert gives auth strategies and policies new names, so
// the names in the reasons can differ.
func samePrincipalsWarning(a, b convert.ConversionIssue) bool {
	if a.Code != convert.BehaviorMayDiffer || !reflect.DeepEqual(a.Source, b.Source) ||
		!strings.Contains(a.Reason, "config.principals.enabled") {
		return false
	}
	return quotedName.ReplaceAllString(a.Reason, `""`) == quotedName.ReplaceAllString(b.Reason, `""`)
}

// sameCollisionWarning reports whether a and b are one budget status auth
// collision warning. Revert gives auth strategies new names, so the names in
// the reasons can differ.
func sameCollisionWarning(a, b convert.ConversionIssue) bool {
	if a.Code != convert.RoutingConflict || !reflect.DeepEqual(a.Source, b.Source) ||
		!strings.Contains(a.Reason, "keeps the first strategy only") {
		return false
	}
	return quotedName.ReplaceAllString(a.Reason, `""`) == quotedName.ReplaceAllString(b.Reason, `""`)
}

// latestConvertOptions targets the newest known release, as the convert
// golden harness does by default.
var latestConvertOptions = convert.Options{MinRuntimeVersion: aimap.LatestVersion.String()}

// forwardOptions mirrors the convert golden options.yaml layout.
type forwardOptions struct {
	convert.Options `yaml:",inline"`
	OutputMode      string `yaml:"output_mode"`
}

func loadForwardOptions(t *testing.T, dir string) forwardOptions {
	t.Helper()
	opts := forwardOptions{Options: latestConvertOptions}
	data, err := os.ReadFile(filepath.Join(dir, "options.yaml"))
	if os.IsNotExist(err) {
		return opts
	}
	require.NoError(t, err, "read options")
	require.NoError(t, yaml.Unmarshal(data, &opts), "parse options")
	return opts
}

func TestStargateOverrideMatchesOneEndpointDefault(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("../convert/testdata/216_kong_stargate/input.yaml")
	require.NoError(t, err)
	input := strings.ReplaceAll(string(src), "type: kong-inference}",
		"type: kong-inference, upstream_url: 'https://us.inference.konghq.com/v1/chat/completions'}")
	defaultTarget := strings.SplitN(string(src), "    targets:\n", 2)[1]
	overrideTarget := strings.SplitN(input, "    targets:\n", 2)[1]
	prefix := strings.SplitN(input, "    targets:\n", 2)[0] + "    targets:\n"
	for _, tc := range []struct{ name, input string }{
		{"override only", input},
		{"override first", prefix + overrideTarget + defaultTarget},
		{"default first", prefix + defaultTarget + overrideTarget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := convert.Options{MinRuntimeVersion: "2.5"}
			first, err := convert.Convert([]byte(tc.input), opts)
			require.NoError(t, err)
			require.Empty(t, first.Issues)
			deck, err := first.Output.ToYAML()
			require.NoError(t, err)
			restored, warnings, err := Revert(deck, Options{})
			require.NoError(t, err)
			require.Empty(t, warnings)
			second, err := convert.Convert(restored, opts)
			require.NoError(t, err)
			reconverted, err := second.Output.ToYAML()
			require.NoError(t, err)
			require.Equal(t, string(deck), string(reconverted))
		})
	}
}

func TestStargateRoundTripKeepsExplicitStripPathFalse(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("../convert/testdata/216_kong_stargate/input.yaml")
	require.NoError(t, err)
	input := strings.Replace(string(src), "route: {paths: [ /ai ]}", "route: {paths: [ /ai ], strip_path: false}", 1)
	require.NotEqual(t, string(src), input)

	opts := convert.Options{MinRuntimeVersion: "2.5"}
	first, err := convert.Convert([]byte(input), opts)
	require.NoError(t, err)
	require.Len(t, first.Issues, 1)
	require.Equal(t, convert.ConfigFieldOverridden, first.Issues[0].Code)
	deck, err := first.Output.ToYAML()
	require.NoError(t, err)
	require.Contains(t, string(deck), aimap.StargateResponsesRouteTag)

	restored, warnings, err := Revert(deck, Options{})
	require.NoError(t, err)
	require.Empty(t, warnings)
	var doc struct {
		Models []struct {
			Name   string `yaml:"name"`
			Config struct {
				Route struct {
					StripPath *bool `yaml:"strip_path"`
				} `yaml:"route"`
			} `yaml:"config"`
		} `yaml:"models"`
	}
	require.NoError(t, yaml.Unmarshal(restored, &doc))
	require.Len(t, doc.Models, 1, "the model must not split: %s", restored)
	require.Equal(t, "inference", doc.Models[0].Name)
	require.NotNil(t, doc.Models[0].Config.Route.StripPath)
	require.False(t, *doc.Models[0].Config.Route.StripPath)

	second, err := convert.Convert(restored, opts)
	require.NoError(t, err)
	reconverted, err := second.Output.ToYAML()
	require.NoError(t, err)
	require.Equal(t, string(deck), string(reconverted))
}

func TestStargateRoundTripPreservesInterleavedTargetOrder(t *testing.T) {
	t.Parallel()

	src, err := os.ReadFile("../convert/testdata/216_kong_stargate/input.yaml")
	require.NoError(t, err)
	prefix, defaultTarget, found := strings.Cut(string(src), "    targets:\n")
	require.True(t, found)
	prefix += "    targets:\n"
	middle := strings.Replace(defaultTarget, "kong/model", "kong/middle", 1)
	opts := convert.Options{MinRuntimeVersion: "2.5"}

	for _, endpoint := range []string{"chat/completions", "responses", "messages"} {
		override := strings.Replace(defaultTarget, "type: kong-inference}",
			"type: kong-inference, upstream_url: 'https://us.inference.konghq.com/v1/"+endpoint+"'}", 1)
		for _, tc := range []struct{ name, targets string }{
			{"default first", defaultTarget + middle + override},
			{"override first", override + middle + defaultTarget},
		} {
			t.Run(endpoint+"/"+tc.name, func(t *testing.T) {
				first, err := convert.Convert([]byte(prefix+tc.targets), opts)
				require.NoError(t, err)
				require.Empty(t, first.Issues)
				before, err := first.Output.ToYAML()
				require.NoError(t, err)
				restored, warnings, err := Revert(before, Options{})
				require.NoError(t, err)
				require.Empty(t, warnings)
				second, err := convert.Convert(restored, opts)
				require.NoError(t, err)
				after, err := second.Output.ToYAML()
				require.NoError(t, err)
				require.Equal(t, string(before), string(after))
			})
		}
	}
}

func TestStargateRoundTripWithAllDefaultURLOverrides(t *testing.T) {
	t.Parallel()

	src, err := os.ReadFile("../convert/testdata/216_kong_stargate/input.yaml")
	require.NoError(t, err)
	prefix, defaultTarget, found := strings.Cut(string(src), "    targets:\n")
	require.True(t, found)
	prefix += "    targets:\n"
	var overrides []string
	for _, endpoint := range []string{"chat/completions", "responses", "messages"} {
		overrides = append(overrides, strings.Replace(defaultTarget, "type: kong-inference}",
			"type: kong-inference, upstream_url: 'https://us.inference.konghq.com/v1/"+endpoint+"'}", 1))
	}
	opts := convert.Options{MinRuntimeVersion: "2.5"}
	for i := 0; i <= len(overrides); i++ {
		t.Run(fmt.Sprintf("default position %d", i), func(t *testing.T) {
			input := prefix + strings.Join(overrides[:i], "") + defaultTarget + strings.Join(overrides[i:], "")
			first, err := convert.Convert([]byte(input), opts)
			require.NoError(t, err)
			require.Empty(t, first.Issues)
			before, err := first.Output.ToYAML()
			require.NoError(t, err)
			restored, warnings, err := Revert(before, Options{})
			require.NoError(t, err)
			require.Empty(t, warnings)
			second, err := convert.Convert(restored, opts)
			require.NoError(t, err)
			after, err := second.Output.ToYAML()
			require.NoError(t, err)
			require.Equal(t, string(before), string(after))
		})
	}
}

func TestStargateRevertWarnsAboutConfiguredAuth(t *testing.T) {
	t.Parallel()

	deck, err := os.ReadFile("../convert/testdata/216_kong_stargate/expected.yaml")
	require.NoError(t, err)
	configured := strings.Replace(string(deck), "        - description: kong/model", `        - auth:
            header_name: Authorization
            header_value: example
          description: kong/model`, 1)
	output, warnings, err := Revert([]byte(configured), Options{})
	require.NoError(t, err)
	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], "Kong Inference uses managed authentication")
	require.Equal(t, 2, strings.Count(string(output), "type: kong-inference"))
	require.NotContains(t, string(output), "kong_stargate")
	require.NotContains(t, string(output), "auth:")
}
