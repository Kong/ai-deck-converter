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
			balancer:     `{algorithm: intelligent, cost_quality_tradeoff: cost, ` + intelligentClassifier + `}`,
			wantTradeoff: 0.4,
		},
		"number passes through": {
			balancer:     `{algorithm: intelligent, cost_quality_tradeoff: 0.3, ` + intelligentClassifier + `}`,
			wantTradeoff: 0.3,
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
			balancer: `{algorithm: intelligent, strategy: margin, cost_quality_tradeoff: cost, ` +
				intelligentClassifier + `}`,
			wantTradeoff: 0.4,
			wantStrategy: "margin",
			wantMargin:   20,
		},
		"margin strategy takes the quality margin": {
			balancer: `{algorithm: intelligent, strategy: margin, cost_quality_tradeoff: quality, ` +
				intelligentClassifier + `}`,
			wantTradeoff: 1,
			wantStrategy: "margin",
			wantMargin:   0,
		},
		"custom number is a percent of the weighted tradeoff": {
			balancer: `{algorithm: intelligent, strategy: weighted, cost_quality_tradeoff: custom, ` +
				`custom_cost_quality_tradeoff: 33, ` + intelligentClassifier + `}`,
			wantTradeoff: 0.33,
			wantStrategy: "weighted",
		},
		"custom number without a strategy is a weighted tradeoff": {
			balancer: `{algorithm: intelligent, cost_quality_tradeoff: custom, custom_cost_quality_tradeoff: 30, ` +
				intelligentClassifier + `}`,
			wantTradeoff: 0.3,
		},
		"null custom number with a preset counts as none": {
			balancer: `{algorithm: intelligent, cost_quality_tradeoff: cost, custom_cost_quality_tradeoff: null, ` +
				intelligentClassifier + `}`,
			wantTradeoff: 0.4,
		},
		"custom number for the weighted strategy": {
			balancer: `{algorithm: intelligent, strategy: weighted, cost_quality_tradeoff: custom, ` +
				`custom_cost_quality_tradeoff: 72, ` + intelligentClassifier + `}`,
			wantTradeoff: 0.72,
			wantStrategy: "weighted",
		},
		"custom number is the margin of the margin strategy": {
			balancer: `{algorithm: intelligent, strategy: margin, cost_quality_tradeoff: custom, ` +
				`custom_cost_quality_tradeoff: 15, ` + intelligentClassifier + `}`,
			wantTradeoff: 0.7,
			wantStrategy: "margin",
			wantMargin:   15,
		},
		"custom zero is the quality margin": {
			balancer: `{algorithm: intelligent, strategy: margin, cost_quality_tradeoff: custom, ` +
				`custom_cost_quality_tradeoff: 0, ` + intelligentClassifier + `}`,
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
		"margin strategy with a numeric tradeoff warns": {
			balancer:    `{algorithm: intelligent, strategy: margin, cost_quality_tradeoff: 0.1, ` + intelligentClassifier + `}`,
			wantWarning: "the margin strategy has no margin for cost_quality_tradeoff 0.1. It uses the cost margin, 20.",
		},
		"unknown version": {
			balancer: `{algorithm: intelligent, version: v2, ` + intelligentClassifier + `}`,
			wantErr:  "intelligent balancer version v2 is unknown",
		},
		"unknown tradeoff": {
			balancer: `{algorithm: intelligent, cost_quality_tradeoff: fast, ` + intelligentClassifier + `}`,
			wantErr:  "cost_quality_tradeoff fast is not cost, balanced, quality, custom or a number from 0 to 1",
		},
		"custom tradeoff without a custom number": {
			balancer: `{algorithm: intelligent, cost_quality_tradeoff: custom, ` + intelligentClassifier + `}`,
			wantErr:  "cost_quality_tradeoff custom needs custom_cost_quality_tradeoff",
		},
		"custom tradeoff with a null custom number": {
			balancer: `{algorithm: intelligent, strategy: weighted, cost_quality_tradeoff: custom, ` +
				`custom_cost_quality_tradeoff: null, ` + intelligentClassifier + `}`,
			wantErr: "cost_quality_tradeoff custom needs custom_cost_quality_tradeoff",
		},
		"custom number above 100": {
			balancer: `{algorithm: intelligent, cost_quality_tradeoff: custom, custom_cost_quality_tradeoff: 101, ` +
				intelligentClassifier + `}`,
			wantErr: "custom_cost_quality_tradeoff 101 is not a whole number from 0 to 100",
		},
		"custom number below 0": {
			balancer: `{algorithm: intelligent, strategy: margin, cost_quality_tradeoff: custom, ` +
				`custom_cost_quality_tradeoff: -1, ` + intelligentClassifier + `}`,
			wantErr: "custom_cost_quality_tradeoff -1 is not a whole number from 0 to 100",
		},
		"custom number that is not a number": {
			balancer: `{algorithm: intelligent, cost_quality_tradeoff: custom, custom_cost_quality_tradeoff: high, ` +
				intelligentClassifier + `}`,
			wantErr: "custom_cost_quality_tradeoff high is not a whole number from 0 to 100",
		},
		"custom number that is not whole": {
			balancer: `{algorithm: intelligent, strategy: margin, cost_quality_tradeoff: custom, ` +
				`custom_cost_quality_tradeoff: 12.5, ` + intelligentClassifier + `}`,
			wantErr: "custom_cost_quality_tradeoff 12.5 is not a whole number from 0 to 100",
		},
		"custom number with a preset": {
			balancer: `{algorithm: intelligent, cost_quality_tradeoff: cost, custom_cost_quality_tradeoff: 30, ` +
				intelligentClassifier + `}`,
			wantErr: "custom_cost_quality_tradeoff is only allowed when cost_quality_tradeoff is custom",
		},
		"custom number with the default tradeoff": {
			balancer: `{algorithm: intelligent, custom_cost_quality_tradeoff: 30, ` + intelligentClassifier + `}`,
			wantErr:  "custom_cost_quality_tradeoff is only allowed when cost_quality_tradeoff is custom",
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
