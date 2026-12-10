package convert

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func intelligentModel(balancer string, formats string) string {
	return `models:
  - name: m
    capabilities: [generate]
    formats: ` + formats + `
    config:
      route: {paths: [/ai]}
      balancer: ` + balancer + `
    targets: [{name: gpt-4o-mini, provider: openai-prod, config: {type: openai}}]
` + overrideProvider
}

const intelligentClassifier = `classifier: {type: custom, url: "https://c.internal", ` +
	`format: /v1/systemone, name: jev-latest, context_window: 4096}`

func TestIntelligentBalancerConfig(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		balancer     string
		wantTradeoff float64
		wantStrategy any
		wantMargin   any
	}{
		"default tradeoff is balanced": {
			balancer:     `{algorithm: intelligent, ` + intelligentClassifier + `}`,
			wantTradeoff: 0.7,
		},
		"cost": {
			balancer:     `{algorithm: intelligent, cost_quality_tradeoff: {type: cost}, ` + intelligentClassifier + `}`,
			wantTradeoff: 0.4,
		},
		"weighted strategy passes through": {
			balancer:     `{algorithm: intelligent, strategy: weighted, ` + intelligentClassifier + `}`,
			wantTradeoff: 0.7,
			wantStrategy: "weighted",
		},
		"margin strategy takes the balanced margin by default": {
			balancer:     `{algorithm: intelligent, strategy: margin, ` + intelligentClassifier + `}`,
			wantTradeoff: 0.7,
			wantStrategy: "margin",
			wantMargin:   10,
		},
		"margin strategy takes the cost margin": {
			balancer: `{algorithm: intelligent, strategy: margin, cost_quality_tradeoff: {type: cost}, ` +
				intelligentClassifier + `}`,
			wantTradeoff: 0.4,
			wantStrategy: "margin",
			wantMargin:   20,
		},
		"margin strategy takes the quality margin": {
			balancer: `{algorithm: intelligent, strategy: margin, cost_quality_tradeoff: {type: quality}, ` +
				intelligentClassifier + `}`,
			wantTradeoff: 1,
			wantStrategy: "margin",
			wantMargin:   0,
		},
		"custom number is a percent of the weighted tradeoff": {
			balancer: `{algorithm: intelligent, strategy: weighted, cost_quality_tradeoff: {type: custom, value: 33}, ` +
				`` + intelligentClassifier + `}`,
			wantTradeoff: 0.33,
			wantStrategy: "weighted",
		},
		"custom number without a strategy is a weighted tradeoff": {
			balancer: `{algorithm: intelligent, cost_quality_tradeoff: {type: custom, value: 30}, ` +
				intelligentClassifier + `}`,
			wantTradeoff: 0.3,
		},
		"custom number for the weighted strategy": {
			balancer: `{algorithm: intelligent, strategy: weighted, cost_quality_tradeoff: {type: custom, value: 72}, ` +
				`` + intelligentClassifier + `}`,
			wantTradeoff: 0.72,
			wantStrategy: "weighted",
		},
		"custom number is the margin of the margin strategy": {
			balancer: `{algorithm: intelligent, strategy: margin, cost_quality_tradeoff: {type: custom, value: 15}, ` +
				`` + intelligentClassifier + `}`,
			wantTradeoff: 0.7,
			wantStrategy: "margin",
			wantMargin:   15,
		},
		"custom zero is the quality margin": {
			balancer: `{algorithm: intelligent, strategy: margin, cost_quality_tradeoff: {type: custom, value: 0}, ` +
				`` + intelligentClassifier + `}`,
			wantTradeoff: 0.7,
			wantStrategy: "margin",
			wantMargin:   0,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			doc, warnings, err := convertDoc([]byte(intelligentModel(tc.balancer, `[{type: openai}]`)), false)
			require.NoError(t, err)
			require.Empty(t, warnings)
			plugins := pluginsNamed(doc, "ai-proxy-advanced")
			require.Len(t, plugins, 1)
			balancer := plugins[0].Config["balancer"].(map[string]any)
			require.Equal(t, "intelligent", balancer["algorithm"])
			require.InDelta(t, tc.wantTradeoff, balancer["cost_quality_tradeoff"], 0)
			require.NotContains(t, balancer, "version")
			require.NotContains(t, balancer, "custom_cost_quality_tradeoff")
			require.Equal(t, tc.wantStrategy, balancer["strategy"])
			require.EqualValues(t, tc.wantMargin, balancer["margin"])
		})
	}
}

func TestIntelligentBalancerIssues(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		balancer    string
		formats     string
		wantErr     string
		wantWarning string
	}{
		"version is dropped silently": {
			balancer: `{algorithm: intelligent, version: v1, ` + intelligentClassifier + `}`,
		},
		"unknown strategy": {
			balancer: `{algorithm: intelligent, strategy: fastest, ` + intelligentClassifier + `}`,
			wantErr:  "intelligent balancer strategy fastest is not weighted or margin",
		},
		"margin is not a model field": {
			balancer: `{algorithm: intelligent, strategy: margin, margin: 5, ` + intelligentClassifier + `}`,
			wantErr:  "config.balancer.margin is not a model field",
		},
		"unknown version": {
			balancer: `{algorithm: intelligent, version: v2, ` + intelligentClassifier + `}`,
			wantErr:  "intelligent balancer version v2 is unknown",
		},
		"string tradeoff": {
			balancer: `{algorithm: intelligent, cost_quality_tradeoff: cost, ` + intelligentClassifier + `}`,
			wantErr:  "cost_quality_tradeoff cost is not an object with a type",
		},
		"numeric tradeoff": {
			balancer: `{algorithm: intelligent, cost_quality_tradeoff: 0.3, ` + intelligentClassifier + `}`,
			wantErr:  "cost_quality_tradeoff 0.3 is not an object with a type",
		},
		"custom_cost_quality_tradeoff is not a model field": {
			balancer: `{algorithm: intelligent, cost_quality_tradeoff: {type: custom, value: 30}, ` +
				`custom_cost_quality_tradeoff: 30, ` + intelligentClassifier + `}`,
			wantErr: "custom_cost_quality_tradeoff is not a model field",
		},
		"unknown tradeoff type": {
			balancer: `{algorithm: intelligent, cost_quality_tradeoff: {type: fast}, ` + intelligentClassifier + `}`,
			wantErr:  "cost_quality_tradeoff type fast is not cost, balanced, quality, custom",
		},
		"tradeoff without a type": {
			balancer: `{algorithm: intelligent, cost_quality_tradeoff: {value: 30}, ` + intelligentClassifier + `}`,
			wantErr:  "cost_quality_tradeoff needs a type",
		},
		"tradeoff with an unknown field": {
			balancer: `{algorithm: intelligent, cost_quality_tradeoff: {type: cost, extra: 1}, ` +
				intelligentClassifier + `}`,
			wantErr: "cost_quality_tradeoff has an unknown field extra",
		},
		"custom tradeoff without a value": {
			balancer: `{algorithm: intelligent, cost_quality_tradeoff: {type: custom}, ` + intelligentClassifier + `}`,
			wantErr:  "cost_quality_tradeoff type custom needs a value",
		},
		"custom tradeoff with a null value": {
			balancer: `{algorithm: intelligent, strategy: weighted, cost_quality_tradeoff: {type: custom, value: null}, ` +
				intelligentClassifier + `}`,
			wantErr: "cost_quality_tradeoff type custom needs a value",
		},
		"custom value above 100": {
			balancer: `{algorithm: intelligent, cost_quality_tradeoff: {type: custom, value: 101}, ` +
				intelligentClassifier + `}`,
			wantErr: "cost_quality_tradeoff value 101 is not a whole number from 0 to 100",
		},
		"custom value below 0": {
			balancer: `{algorithm: intelligent, strategy: margin, cost_quality_tradeoff: {type: custom, value: -1}, ` +
				intelligentClassifier + `}`,
			wantErr: "cost_quality_tradeoff value -1 is not a whole number from 0 to 100",
		},
		"custom value that is not a number": {
			balancer: `{algorithm: intelligent, cost_quality_tradeoff: {type: custom, value: high}, ` +
				intelligentClassifier + `}`,
			wantErr: "cost_quality_tradeoff value high is not a whole number from 0 to 100",
		},
		"custom value that is not whole": {
			balancer: `{algorithm: intelligent, strategy: margin, cost_quality_tradeoff: {type: custom, value: 12.5}, ` +
				intelligentClassifier + `}`,
			wantErr: "cost_quality_tradeoff value 12.5 is not a whole number from 0 to 100",
		},
		"value with a preset": {
			balancer: `{algorithm: intelligent, cost_quality_tradeoff: {type: cost, value: 30}, ` +
				intelligentClassifier + `}`,
			wantErr: "cost_quality_tradeoff value is only allowed when the type is custom",
		},
		"missing classifier": {
			balancer: `{algorithm: intelligent}`,
			wantErr:  "the intelligent balancer needs a classifier",
		},
		"classifier auth params and extra headers warn": {
			balancer: `{algorithm: intelligent, classifier: {type: custom, url: "https://c.internal", ` +
				`auth: {type: basic, headers: [{name: A, value: a}, {name: B, value: b}], ` +
				`params: [{name: key, value: k}]}}}`,
			wantWarning: "the classifier auth keeps only its first header and drops params, headers[1]",
		},
		"passthrough format": {
			balancer: `{algorithm: intelligent, ` + intelligentClassifier + `}`,
			formats:  `[{type: passthrough}]`,
			wantErr:  "the passthrough format cannot use the intelligent balancer algorithm",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			formats := tc.formats
			if formats == "" {
				formats = `[{type: openai}]`
			}
			_, warnings, err := convertDoc([]byte(intelligentModel(tc.balancer, formats)), false)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			if tc.wantWarning == "" {
				require.Empty(t, warnings)
				return
			}
			require.Len(t, warnings, 1)
			require.Contains(t, warnings[0], tc.wantWarning)
		})
	}
}
