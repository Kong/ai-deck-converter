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

	got, change := balancerFromConfig(map[string]any{
		"algorithm":             "intelligent",
		"cost_quality_tradeoff": 0.4,
		"classifier": map[string]any{
			"type": "custom",
			"auth": map[string]any{"header_name": "Authorization", "header_value": "Bearer k"},
		},
	}, nil, nil, nil)

	require.Nil(t, change)
	require.Equal(t, "intelligent", got.Algorithm)
	require.Equal(t, map[string]any{"type": "cost"}, got.Fields["cost_quality_tradeoff"])
	require.Equal(t, map[string]any{
		"type":    "basic",
		"headers": []any{map[string]any{"name": "Authorization", "value": "Bearer k"}},
	}, got.Fields["classifier"].(map[string]any)["auth"])
}

func TestIntelligentBalancerTradeoffFromConfig(t *testing.T) {
	t.Parallel()

	preset := func(name string) map[string]any { return map[string]any{"type": name} }
	custom := func(n int) map[string]any { return map[string]any{"type": "custom", "value": n} }
	cases := map[string]struct {
		cfg          map[string]any
		wantTradeoff any
		wantChange   *tradeoffChange
	}{
		"preset margin keeps the preset": {
			cfg:          map[string]any{"strategy": "margin", "cost_quality_tradeoff": 0.4, "margin": 20.0},
			wantTradeoff: preset("cost"),
		},
		"other margin is a custom number": {
			cfg:          map[string]any{"strategy": "margin", "cost_quality_tradeoff": 0.5, "margin": 15.0},
			wantTradeoff: custom(15),
		},
		"margin that is not whole is the nearest custom number": {
			cfg:          map[string]any{"strategy": "margin", "cost_quality_tradeoff": 0.7, "margin": 12.5},
			wantTradeoff: custom(13),
			wantChange:   &tradeoffChange{field: "margin", from: 12.5, to: 13},
		},
		"margin within epsilon of a whole number is that custom number": {
			cfg:          map[string]any{"strategy": "margin", "cost_quality_tradeoff": 0.7, "margin": 15 + 1e-12},
			wantTradeoff: custom(15),
		},
		"margin outside the custom range is dropped": {
			cfg:          map[string]any{"strategy": "margin", "cost_quality_tradeoff": 0.7, "margin": 120.0},
			wantTradeoff: preset("balanced"),
		},
		"weighted strategy drops the margin": {
			cfg:          map[string]any{"strategy": "weighted", "cost_quality_tradeoff": 0.7, "margin": 15.0},
			wantTradeoff: preset("balanced"),
		},
		"weighted number is a custom number": {
			cfg:          map[string]any{"strategy": "weighted", "cost_quality_tradeoff": 0.3},
			wantTradeoff: custom(30),
		},
		"weighted number within epsilon of a percent is a custom number": {
			cfg:          map[string]any{"strategy": "weighted", "cost_quality_tradeoff": 0.33 + 1e-13},
			wantTradeoff: custom(33),
		},
		"weighted number that is no whole percent is the nearest custom number": {
			cfg:          map[string]any{"strategy": "weighted", "cost_quality_tradeoff": 0.333},
			wantTradeoff: custom(33),
			wantChange:   &tradeoffChange{field: "cost_quality_tradeoff", from: 0.333, to: 33},
		},
		"weighted number outside the custom range is dropped": {
			cfg:        map[string]any{"strategy": "weighted", "cost_quality_tradeoff": 1.5},
			wantChange: &tradeoffChange{field: "cost_quality_tradeoff", from: 1.5, dropped: true},
		},
		"number without a strategy is a weighted custom number": {
			cfg:          map[string]any{"cost_quality_tradeoff": 0.3},
			wantTradeoff: custom(30),
		},
		"margin strategy number that is no preset gives the margin as a custom number": {
			cfg:          map[string]any{"strategy": "margin", "cost_quality_tradeoff": 0.3, "margin": 20.0},
			wantTradeoff: custom(20),
		},
		"margin strategy number that is no preset without a margin is dropped": {
			cfg:        map[string]any{"strategy": "margin", "cost_quality_tradeoff": 0.3},
			wantChange: &tradeoffChange{field: "cost_quality_tradeoff", from: 0.3, dropped: true},
		},
		"no number stays out": {
			cfg: map[string]any{"strategy": "weighted"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := map[string]any{"algorithm": "intelligent"}
			maps.Copy(cfg, tc.cfg)
			got, change := balancerFromConfig(cfg, nil, nil, nil)
			require.Equal(t, tc.wantChange, change)
			require.Equal(t, tc.wantTradeoff, got.Fields["cost_quality_tradeoff"])
			require.NotContains(t, got.Fields, "margin")
		})
	}
}

// Another algorithm keeps its fields as they are.
func TestBalancerFromConfigKeepsOtherAlgorithms(t *testing.T) {
	t.Parallel()

	got, change := balancerFromConfig(map[string]any{"algorithm": "lowest-usage", "cost_quality_tradeoff": 0.0},
		nil, nil, nil)
	require.Nil(t, change)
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
		`whole custom number, so it reverts as the nearest, cost_quality_tradeoff value 13, and the ` +
		`balancer may behave differently`}, warnings)
	require.Contains(t, string(aigwYAML), "value: 13\n")

	_, _, err = Revert([]byte(deck), Options{Strict: true})
	require.ErrorContains(t, err, "margin 12.5 is not a whole custom number")
}

// A weighted data plane number outside 0 to 1 has no API value. Revert drops
// it with a warning.
func TestIntelligentBalancerOutOfRangeTradeoffWarns(t *testing.T) {
	t.Parallel()

	golden, err := os.ReadFile(filepath.Join(
		"..", "convert", "testdata", "163_model_intelligent_balancer_custom_tradeoff", "expected.yaml"))
	require.NoError(t, err)
	deck := strings.Replace(string(golden), "cost_quality_tradeoff: 0.3\n", "cost_quality_tradeoff: 1.5\n", 1)
	require.NotEqual(t, string(golden), deck)

	_, warnings, err := Revert([]byte(deck), Options{})
	require.NoError(t, err)
	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], "no API cost_quality_tradeoff gives the intelligent balancer "+
		"cost_quality_tradeoff 1.5, so revert drops it")
}
