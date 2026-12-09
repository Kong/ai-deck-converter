package aimap

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
)

const (
	// IntelligentAlgorithm is the balancer algorithm that FeatureIntelligentBalancer
	// gates.
	IntelligentAlgorithm = "intelligent"
	// DefaultCostQualityTradeoff is the API default type. The data plane
	// requires a value for the intelligent algorithm.
	DefaultCostQualityTradeoff = "balanced"
	// DefaultIntelligentVersion is the only intelligent algorithm version.
	DefaultIntelligentVersion = "v1"
	// WeightedStrategy is the intelligent strategy that reads
	// cost_quality_tradeoff.
	WeightedStrategy = "weighted"
	// MarginStrategy is the intelligent strategy that reads margin.
	MarginStrategy = "margin"
	// CustomCostQualityTradeoff is the cost_quality_tradeoff type that takes
	// its number from the value field.
	CustomCostQualityTradeoff = "custom"
)

// IntelligentStrategies are the strategy values of the intelligent balancer.
var IntelligentStrategies = []string{WeightedStrategy, MarginStrategy}

// IntelligentAPIOnlyKeys are intelligent balancer fields that the
// ai-proxy-advanced schema does not have.
var IntelligentAPIOnlyKeys = []string{"version"}

// CostQualityTradeoffTypes are the API cost_quality_tradeoff types.
var CostQualityTradeoffTypes = []string{"cost", "balanced", "quality", CustomCostQualityTradeoff}

// CostQualityTradeoff is the API cost_quality_tradeoff object.
type CostQualityTradeoff struct {
	Type string
	// Value is the custom number. Only the custom type has one.
	Value float64
}

// ToAPI returns the API form of t.
func (t CostQualityTradeoff) ToAPI() map[string]any {
	if t.Type != CustomCostQualityTradeoff {
		return map[string]any{"type": t.Type}
	}
	return map[string]any{"type": t.Type, "value": int(t.Value)}
}

// TradeoffError is an invalid API cost_quality_tradeoff. Field is the key of
// the object that is wrong, or empty for the whole object.
type TradeoffError struct {
	Field   string
	Missing bool
	Msg     string
}

func (e *TradeoffError) Error() string { return e.Msg }

// ParseCostQualityTradeoff reads an API cost_quality_tradeoff. Nil gives the
// default type.
func ParseCostQualityTradeoff(v any) (CostQualityTradeoff, error) {
	if v == nil {
		return CostQualityTradeoff{Type: DefaultCostQualityTradeoff}, nil
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return CostQualityTradeoff{}, &TradeoffError{
			Msg: fmt.Sprintf("cost_quality_tradeoff %v is not an object with a type", v),
		}
	}
	for _, key := range slices.Sorted(maps.Keys(obj)) {
		if key != "type" && key != "value" {
			return CostQualityTradeoff{}, &TradeoffError{
				Field: key, Msg: fmt.Sprintf("cost_quality_tradeoff has an unknown field %s", key),
			}
		}
	}
	typ := obj["type"]
	if typ == nil {
		return CostQualityTradeoff{}, &TradeoffError{
			Field: "type", Missing: true, Msg: "cost_quality_tradeoff needs a type",
		}
	}
	name, _ := typ.(string)
	if !slices.Contains(CostQualityTradeoffTypes, name) {
		return CostQualityTradeoff{}, &TradeoffError{
			Field: "type",
			Msg: fmt.Sprintf("cost_quality_tradeoff type %v is not %s",
				typ, strings.Join(CostQualityTradeoffTypes, ", ")),
		}
	}
	value := obj["value"]
	if name != CustomCostQualityTradeoff {
		if value != nil {
			return CostQualityTradeoff{}, &TradeoffError{
				Field: "value", Msg: "cost_quality_tradeoff value is only allowed when the type is custom",
			}
		}
		return CostQualityTradeoff{Type: name}, nil
	}
	if value == nil {
		return CostQualityTradeoff{}, &TradeoffError{
			Field: "value", Missing: true, Msg: "cost_quality_tradeoff type custom needs a value",
		}
	}
	n, ok := CustomValue(value)
	if !ok {
		return CostQualityTradeoff{}, &TradeoffError{
			Field: "value",
			Msg:   fmt.Sprintf("cost_quality_tradeoff value %v is not a whole number from 0 to 100", value),
		}
	}
	return CostQualityTradeoff{Type: name, Value: n}, nil
}

// The plugin numbers of the API presets. At 0.5 the best and the cheapest
// target often tie, so balanced leans toward quality. Cost keeps some weight
// on quality.
const (
	tradeoffCost     = 0.4
	tradeoffBalanced = 0.7
	tradeoffQuality  = 1.0
)

// costQualityTradeoffs maps the API presets to the ai-proxy-advanced number.
var costQualityTradeoffs = map[string]float64{
	"cost":     tradeoffCost,
	"balanced": tradeoffBalanced,
	"quality":  tradeoffQuality,
}

// CostQualityTradeoffToPlugin returns the plugin number for an API preset. It
// returns false for any other value.
func CostQualityTradeoffToPlugin(preset string) (float64, bool) {
	n, ok := costQualityTradeoffs[preset]
	return n, ok
}

// PresetFromPlugin returns the API preset for a plugin number. It returns
// false when no preset gives the number.
func PresetFromPlugin(v any) (string, bool) {
	n, ok := toFloat(v)
	if !ok {
		return "", false
	}
	for name, want := range costQualityTradeoffs {
		if n == want {
			return name, true
		}
	}
	return "", false
}

// The margin strategy margins of the presets, in points of pass rate.
const (
	marginCost     = 20.0
	marginBalanced = 10.0
	marginQuality  = 0.0
)

// presetMargins maps the API presets to the margin strategy margin. The API
// has no margin field.
var presetMargins = map[string]float64{
	"cost":     marginCost,
	"balanced": marginBalanced,
	"quality":  marginQuality,
}

// PresetMargin returns the margin for an API preset. It returns false for any
// other value.
func PresetMargin(preset string) (float64, bool) {
	n, ok := presetMargins[preset]
	return n, ok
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
// customEpsilon from it. ok is false when the preset gives the same margin,
// or for anything but a margin from 0 to 100.
func CustomFromMargin(preset string, margin any) (n float64, exact, ok bool) {
	m, ok := toFloat(margin)
	if !ok {
		return 0, false, false
	}
	if presetMargin, ok := PresetMargin(preset); ok && presetMargin == m {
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
