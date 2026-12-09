package revert

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIntelligentBalancerFromConfig(t *testing.T) {
	t.Parallel()

	got, rounded := balancerFromConfig(map[string]any{
		"algorithm":             "intelligent",
		"cost_quality_tradeoff": 0.4,
		"classifier": map[string]any{
			"type": "custom",
			"auth": map[string]any{"header_name": "Authorization", "header_value": "Bearer k"},
		},
	}, nil, nil, nil)

	require.Nil(t, rounded)
	require.Equal(t, "intelligent", got.Algorithm)
	require.Equal(t, "cost", got.Fields["cost_quality_tradeoff"])
	require.Equal(t, map[string]any{
		"type":    "basic",
		"headers": []any{map[string]any{"name": "Authorization", "value": "Bearer k"}},
	}, got.Fields["classifier"].(map[string]any)["auth"])
}

func TestIntelligentBalancerTradeoffFromConfig(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		cfg          map[string]any
		wantTradeoff any
		wantCustom   any
		wantRounded  *customRounding
	}{
		"preset margin keeps the preset": {
			cfg:          map[string]any{"strategy": "margin", "cost_quality_tradeoff": 0.4, "margin": 20.0},
			wantTradeoff: "cost",
		},
		"other margin is a custom number": {
			cfg:          map[string]any{"strategy": "margin", "cost_quality_tradeoff": 0.5, "margin": 15.0},
			wantTradeoff: "custom",
			wantCustom:   15.0,
		},
		"margin that is not whole is the nearest custom number": {
			cfg:          map[string]any{"strategy": "margin", "cost_quality_tradeoff": 0.7, "margin": 12.5},
			wantTradeoff: "custom",
			wantCustom:   13.0,
			wantRounded:  &customRounding{field: "margin", from: 12.5, to: 13},
		},
		"margin within epsilon of a whole number is that custom number": {
			cfg:          map[string]any{"strategy": "margin", "cost_quality_tradeoff": 0.7, "margin": 15 + 1e-12},
			wantTradeoff: "custom",
			wantCustom:   15.0,
		},
		"margin outside the custom range is dropped": {
			cfg:          map[string]any{"strategy": "margin", "cost_quality_tradeoff": 0.7, "margin": 120.0},
			wantTradeoff: "balanced",
		},
		"weighted strategy drops the margin": {
			cfg:          map[string]any{"strategy": "weighted", "cost_quality_tradeoff": 0.7, "margin": 15.0},
			wantTradeoff: "balanced",
		},
		"weighted number is a custom number": {
			cfg:          map[string]any{"strategy": "weighted", "cost_quality_tradeoff": 0.3},
			wantTradeoff: "custom",
			wantCustom:   30.0,
		},
		"weighted number within epsilon of a percent is a custom number": {
			cfg:          map[string]any{"strategy": "weighted", "cost_quality_tradeoff": 0.33 + 1e-13},
			wantTradeoff: "custom",
			wantCustom:   33.0,
		},
		"weighted number that is no whole percent is the nearest custom number": {
			cfg:          map[string]any{"strategy": "weighted", "cost_quality_tradeoff": 0.333},
			wantTradeoff: "custom",
			wantCustom:   33.0,
			wantRounded:  &customRounding{field: "cost_quality_tradeoff", from: 0.333, to: 33},
		},
		"weighted number outside the custom range stays a number": {
			cfg:          map[string]any{"strategy": "weighted", "cost_quality_tradeoff": 1.5},
			wantTradeoff: 1.5,
		},
		"number without a strategy is a weighted custom number": {
			cfg:          map[string]any{"cost_quality_tradeoff": 0.3},
			wantTradeoff: "custom",
			wantCustom:   30.0,
		},
		"margin strategy number with a preset margin stays a number": {
			cfg:          map[string]any{"strategy": "margin", "cost_quality_tradeoff": 0.3, "margin": 20.0},
			wantTradeoff: 0.3,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := map[string]any{"algorithm": "intelligent"}
			maps.Copy(cfg, tc.cfg)
			got, rounded := balancerFromConfig(cfg, nil, nil, nil)
			require.Equal(t, tc.wantRounded, rounded)
			require.Equal(t, tc.wantTradeoff, got.Fields["cost_quality_tradeoff"])
			require.Equal(t, tc.wantCustom, got.Fields["custom_cost_quality_tradeoff"])
			require.NotContains(t, got.Fields, "margin")
		})
	}
}

// Another algorithm keeps its fields as they are.
func TestBalancerFromConfigKeepsOtherAlgorithms(t *testing.T) {
	t.Parallel()

	got, rounded := balancerFromConfig(map[string]any{"algorithm": "lowest-usage", "cost_quality_tradeoff": 0.0},
		nil, nil, nil)
	require.Nil(t, rounded)
	require.InDelta(t, 0.0, got.Fields["cost_quality_tradeoff"], 0)
}

// A data plane margin that no whole custom number gives reverts as the
// nearest one, with a warning that names both.
func TestIntelligentBalancerRoundedCustomWarns(t *testing.T) {
	t.Parallel()

	golden, err := os.ReadFile(filepath.Join(
		"..", "convert", "testdata", "163_model_intelligent_balancer_custom_tradeoff", "expected.yaml"))
	require.NoError(t, err)
	deck := strings.Replace(string(golden), "margin: 15\n", "margin: 12.5\n", 1)
	require.NotEqual(t, string(golden), deck)

	aigwYAML, warnings, err := Revert([]byte(deck), Options{})
	require.NoError(t, err)
	require.Equal(t, []string{`model "margin-custom-model": the intelligent balancer margin 12.5 is not a ` +
		`whole custom number, so it reverts as the nearest, custom_cost_quality_tradeoff 13, and the ` +
		`balancer may behave differently`}, warnings)
	require.Contains(t, string(aigwYAML), "custom_cost_quality_tradeoff: 13\n")

	_, _, err = Revert([]byte(deck), Options{Strict: true})
	require.ErrorContains(t, err, "margin 12.5 is not a whole custom number")
}
