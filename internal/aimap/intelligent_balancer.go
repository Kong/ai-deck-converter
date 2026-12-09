package aimap

import (
	"fmt"
	"maps"
	"math"
	"slices"
)

const (
	// IntelligentAlgorithm is the balancer algorithm that FeatureIntelligentBalancer
	// gates.
	IntelligentAlgorithm = "intelligent"
	// DefaultCostQualityTradeoff is the API default. The data plane requires a
	// value for the intelligent algorithm.
	DefaultCostQualityTradeoff = "balanced"
	// DefaultIntelligentVersion is the only intelligent algorithm version.
	DefaultIntelligentVersion = "v1"
	// WeightedStrategy is the intelligent strategy that reads
	// cost_quality_tradeoff.
	WeightedStrategy = "weighted"
	// MarginStrategy is the intelligent strategy that reads margin.
	MarginStrategy = "margin"
	// CustomCostQualityTradeoff is the cost_quality_tradeoff value that takes
	// its number from CustomCostQualityTradeoffKey.
	CustomCostQualityTradeoff = "custom"
	// CustomCostQualityTradeoffKey is the API field of the custom number.
	CustomCostQualityTradeoffKey = "custom_cost_quality_tradeoff"
)

// IntelligentStrategies are the strategy values of the intelligent balancer.
var IntelligentStrategies = []string{WeightedStrategy, MarginStrategy}

// IntelligentAPIOnlyKeys are intelligent balancer fields that the
// ai-proxy-advanced schema does not have.
var IntelligentAPIOnlyKeys = []string{"version", CustomCostQualityTradeoffKey}

// The ai-proxy-advanced cost_quality_tradeoff reads 0 as the cheapest target
// and 1 as the highest quality.
const (
	tradeoffMin = 0.0
	tradeoffMax = 1.0
)

// The plugin numbers of the API values. At 0.5 the best and the cheapest
// target often tie, so balanced leans toward quality. Cost keeps some weight
// on quality.
const (
	tradeoffCost     = 0.4
	tradeoffBalanced = 0.7
	tradeoffQuality  = 1.0
)

// costQualityTradeoffs maps the API values to the ai-proxy-advanced number.
var costQualityTradeoffs = map[string]float64{
	"cost":     tradeoffCost,
	"balanced": tradeoffBalanced,
	"quality":  tradeoffQuality,
}

// CostQualityTradeoffToPlugin returns the plugin number for an API value. It
// also accepts a number. It returns false for any other value.
func CostQualityTradeoffToPlugin(v any) (float64, bool) {
	if s, ok := v.(string); ok {
		n, known := costQualityTradeoffs[s]
		return n, known
	}
	n, ok := toFloat(v)
	// The negated range check also rejects NaN.
	if !ok || !(n >= tradeoffMin && n <= tradeoffMax) {
		return 0, false
	}
	return n, true
}

// CostQualityTradeoffFromPlugin returns the API value for a plugin number. A
// number with no API value stays a number.
func CostQualityTradeoffFromPlugin(v any) any {
	n, ok := toFloat(v)
	if !ok {
		return v
	}
	for name, want := range costQualityTradeoffs {
		if n == want {
			return name
		}
	}
	return v
}

// The margin strategy margins of the presets, in points of pass rate.
const (
	marginCost     = 20.0
	marginBalanced = 10.0
	marginQuality  = 0.0
)

// A numeric cost_quality_tradeoff takes the nearest preset. The bounds are
// the midpoints between the preset numbers.
const (
	costBelow    = (tradeoffCost + tradeoffBalanced) / 2
	qualityAbove = (tradeoffBalanced + tradeoffQuality) / 2
)

// presetMargins maps the API cost_quality_tradeoff values to the margin
// strategy margin. The API has no margin field.
var presetMargins = map[string]float64{
	"cost":     marginCost,
	"balanced": marginBalanced,
	"quality":  marginQuality,
}

// PresetMargin returns the margin for a cost_quality_tradeoff value and the
// preset it comes from. A number from 0 to 1 takes the nearest preset.
// PresetMargin returns false for any other value.
func PresetMargin(v any) (float64, string, bool) {
	if s, ok := v.(string); ok {
		n, known := presetMargins[s]
		if !known {
			return 0, "", false
		}
		return n, s, true
	}
	n, ok := CostQualityTradeoffToPlugin(v)
	if !ok {
		return 0, "", false
	}
	preset := "balanced"
	switch {
	case n < costBelow:
		preset = "cost"
	case n > qualityAbove:
		preset = "quality"
	}
	return presetMargins[preset], preset, true
}

// customMax is the largest custom number. The weighted strategy reads it as a
// percent of the tradeoff. The margin strategy reads it as points of pass rate.
const customMax = 100.0

// CustomValue returns a custom number: a whole number from 0 to 100. It
// returns false for any other value.
func CustomValue(v any) (float64, bool) {
	n, ok := toFloat(v)
	// The negated range check also rejects NaN.
	if !ok || !(n >= 0 && n <= customMax) || n != math.Trunc(n) {
		return 0, false
	}
	return n, true
}

// CustomToPlugin returns the plugin cost_quality_tradeoff of the weighted
// strategy for a custom number. A whole number over 100 has no division
// noise: 33 gives 0.33.
func CustomToPlugin(n float64) float64 {
	return n / customMax
}

// customEpsilon is how far a data plane number on the custom scale may be from
// a whole number and still count as that custom number.
const customEpsilon = 1e-9

// nearestCustom returns the nearest custom number to x, a number from 0 to 100
// on the custom scale. exact is false when x is more than customEpsilon from
// it. ok is false when x is outside 0 to 100.
func nearestCustom(x float64) (n float64, exact, ok bool) {
	// The negated range check also rejects NaN.
	if !(x >= 0 && x <= customMax) {
		return 0, false, false
	}
	n = math.Round(x)
	return n, math.Abs(x-n) <= customEpsilon, true
}

// CustomFromPlugin returns the custom number for a weighted strategy plugin
// cost_quality_tradeoff: the whole number nearest to the plugin number times
// 100. exact is false when the plugin number times 100 is more than
// customEpsilon from it. ok is false for anything but a number from 0 to 1.
func CustomFromPlugin(v any) (n float64, exact, ok bool) {
	p, ok := toFloat(v)
	if !ok {
		return 0, false, false
	}
	return nearestCustom(p * customMax)
}

// CustomFromMargin returns the custom number for a margin strategy margin: the
// whole number nearest to it. exact is false when the margin is more than
// customEpsilon from it. ok is false when the tradeoff preset gives the same
// margin, or for anything but a margin from 0 to 100.
func CustomFromMargin(tradeoff, margin any) (n float64, exact, ok bool) {
	m, ok := toFloat(margin)
	if !ok {
		return 0, false, false
	}
	if preset, _, ok := PresetMargin(tradeoff); ok && preset == m {
		return 0, false, false
	}
	return nearestCustom(m)
}

// ClassifierToPlugin changes the API classifier to the ai-proxy-advanced form.
// The API auth {type, headers: [{name, value}]} becomes {header_name,
// header_value}.
func ClassifierToPlugin(classifier map[string]any) map[string]any {
	out := maps.Clone(classifier)
	auth, ok := classifier["auth"].(map[string]any)
	if !ok {
		return out
	}
	delete(out, "auth")
	headers, _ := auth["headers"].([]any)
	if len(headers) == 0 {
		return out
	}
	header, _ := headers[0].(map[string]any)
	pluginAuth := map[string]any{}
	if name, ok := header["name"]; ok {
		pluginAuth["header_name"] = name
	}
	if value, ok := header["value"]; ok {
		pluginAuth["header_value"] = value
	}
	out["auth"] = pluginAuth
	return out
}

// ClassifierAuthDropped returns the classifier auth fields that
// ClassifierToPlugin leaves out, sorted. Each path is relative to the auth
// block.
func ClassifierAuthDropped(classifier map[string]any) []string {
	auth, ok := classifier["auth"].(map[string]any)
	if !ok {
		return nil
	}
	var dropped []string
	for _, key := range slices.Sorted(maps.Keys(auth)) {
		if key != "type" && key != "headers" {
			dropped = append(dropped, key)
		}
	}
	headers, _ := auth["headers"].([]any)
	for i := 1; i < len(headers); i++ {
		dropped = append(dropped, fmt.Sprintf("headers[%d]", i))
	}
	return dropped
}

// ClassifierFromPlugin reverses ClassifierToPlugin.
func ClassifierFromPlugin(classifier map[string]any) map[string]any {
	out := maps.Clone(classifier)
	auth, ok := classifier["auth"].(map[string]any)
	if !ok {
		return out
	}
	if _, hasName := auth["header_name"]; !hasName {
		if _, hasValue := auth["header_value"]; !hasValue {
			delete(out, "auth")
			return out
		}
	}
	header := map[string]any{}
	if name, ok := auth["header_name"]; ok {
		header["name"] = name
	}
	if value, ok := auth["header_value"]; ok {
		header["value"] = value
	}
	out["auth"] = map[string]any{"type": "basic", "headers": []any{header}}
	return out
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	default:
		return 0, false
	}
}
