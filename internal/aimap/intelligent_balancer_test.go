package aimap

import (
	"fmt"
	"math"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCostQualityTradeoff(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		in     string
		want   float64
		wantOK bool
	}{
		"cost":     {in: "cost", want: 0.4, wantOK: true},
		"balanced": {in: "balanced", want: 0.7, wantOK: true},
		"quality":  {in: "quality", want: 1, wantOK: true},
		"custom":   {in: "custom"},
		"unknown":  {in: "fast"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok := CostQualityTradeoffToPlugin(tc.in)
			require.Equal(t, tc.wantOK, ok)
			require.InDelta(t, tc.want, got, 0)
		})
	}

	for number, want := range map[any]string{0.4: "cost", 0.7: "balanced", 1.0: "quality", 1: "quality"} {
		got, ok := PresetFromPlugin(number)
		require.True(t, ok, number)
		require.Equal(t, want, got)
	}
	for _, number := range []any{0.25, "cost", nil} {
		_, ok := PresetFromPlugin(number)
		require.False(t, ok, number)
	}
}

func TestParseCostQualityTradeoff(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		in          any
		want        CostQualityTradeoff
		wantField   string
		wantMissing bool
		wantErr     string
	}{
		"missing is balanced": {in: nil, want: CostQualityTradeoff{Type: "balanced"}},
		"cost":                {in: map[string]any{"type": "cost"}, want: CostQualityTradeoff{Type: "cost"}},
		"quality":             {in: map[string]any{"type": "quality"}, want: CostQualityTradeoff{Type: "quality"}},
		"null value":          {in: map[string]any{"type": "cost", "value": nil}, want: CostQualityTradeoff{Type: "cost"}},
		"custom": {
			in:   map[string]any{"type": "custom", "value": 30},
			want: CostQualityTradeoff{Type: "custom", Value: 30},
		},
		"string": {in: "cost", wantErr: "cost_quality_tradeoff cost is not an object with a type"},
		"number": {in: 0.3, wantErr: "cost_quality_tradeoff 0.3 is not an object with a type"},
		"no type": {
			in: map[string]any{"value": 30}, wantField: "type", wantMissing: true,
			wantErr: "cost_quality_tradeoff needs a type",
		},
		"unknown type": {
			in: map[string]any{"type": "fast"}, wantField: "type",
			wantErr: "cost_quality_tradeoff type fast is not cost, balanced, quality, custom",
		},
		"unknown field": {
			in: map[string]any{"type": "cost", "extra": 1}, wantField: "extra",
			wantErr: "cost_quality_tradeoff has an unknown field extra",
		},
		"value with a preset": {
			in: map[string]any{"type": "cost", "value": 30}, wantField: "value",
			wantErr: "cost_quality_tradeoff value is only allowed when the type is custom",
		},
		"custom without a value": {
			in: map[string]any{"type": "custom"}, wantField: "value", wantMissing: true,
			wantErr: "cost_quality_tradeoff type custom needs a value",
		},
		"custom with a fraction": {
			in: map[string]any{"type": "custom", "value": 12.5}, wantField: "value",
			wantErr: "cost_quality_tradeoff value 12.5 is not a whole number from 0 to 100",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseCostQualityTradeoff(tc.in)
			if tc.wantErr == "" {
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
				return
			}
			var tradeoffErr *TradeoffError
			require.ErrorAs(t, err, &tradeoffErr)
			require.Equal(t, tc.wantErr, tradeoffErr.Msg)
			require.Equal(t, tc.wantField, tradeoffErr.Field)
			require.Equal(t, tc.wantMissing, tradeoffErr.Missing)
		})
	}

	require.Equal(t, map[string]any{"type": "cost"}, CostQualityTradeoff{Type: "cost"}.ToAPI())
	require.Equal(t, map[string]any{"type": "custom", "value": 30},
		CostQualityTradeoff{Type: "custom", Value: 30}.ToAPI())
}

func TestClassifierAuthRoundTrip(t *testing.T) {
	t.Parallel()

	api := map[string]any{
		"type": "custom",
		"url":  "https://classifier.internal",
		"auth": map[string]any{
			"type":    "basic",
			"headers": []any{map[string]any{"name": "Authorization", "value": "Bearer k"}},
		},
	}
	plugin := ClassifierToPlugin(api)
	require.Equal(t, map[string]any{"header_name": "Authorization", "header_value": "Bearer k"}, plugin["auth"])
	require.Equal(t, "https://classifier.internal", plugin["url"])
	require.Equal(t, api, ClassifierFromPlugin(plugin))

	noHeaders := ClassifierToPlugin(map[string]any{"type": "custom", "auth": map[string]any{"type": "basic"}})
	require.NotContains(t, noHeaders, "auth")

	noAuth := map[string]any{"type": "custom"}
	require.Equal(t, noAuth, ClassifierToPlugin(noAuth))
	require.Equal(t, noAuth, ClassifierFromPlugin(noAuth))
	require.Equal(t, noAuth, ClassifierFromPlugin(map[string]any{"type": "custom", "auth": map[string]any{}}))
}

func TestClassifierAuthDropped(t *testing.T) {
	t.Parallel()

	require.Nil(t, ClassifierAuthDropped(map[string]any{"type": "custom"}))
	require.Empty(t, ClassifierAuthDropped(map[string]any{"auth": map[string]any{
		"type":    "basic",
		"headers": []any{map[string]any{"name": "A", "value": "a"}},
	}}))
	require.Equal(t, []string{"params", "headers[1]"}, ClassifierAuthDropped(map[string]any{"auth": map[string]any{
		"type":    "basic",
		"params":  []any{map[string]any{"name": "key", "value": "k"}},
		"headers": []any{map[string]any{"name": "A"}, map[string]any{"name": "B"}},
	}}))
}

func TestPresetMargin(t *testing.T) {
	t.Parallel()

	for preset, want := range map[string]float64{"cost": 20, "balanced": 10, "quality": 0} {
		got, ok := PresetMargin(preset)
		require.True(t, ok, preset)
		require.InDelta(t, want, got, 0, preset)
	}
	for _, other := range []string{"custom", "fast", ""} {
		_, ok := PresetMargin(other)
		require.False(t, ok, other)
	}
}

func TestCustomValue(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		in     any
		want   float64
		wantOK bool
	}{
		"zero":          {in: 0, want: 0, wantOK: true},
		"integer":       {in: 30, want: 30, wantOK: true},
		"float integer": {in: 72.0, want: 72, wantOK: true},
		"fraction":      {in: 72.5},
		"hundred":       {in: 100, want: 100, wantOK: true},
		"below zero":    {in: -1},
		"above 100":     {in: 100.5},
		"string":        {in: "30"},
		"preset":        {in: "cost"},
		"not a number":  {in: math.NaN()},
		"missing":       {in: nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok := CustomValue(tc.in)
			require.Equal(t, tc.wantOK, ok)
			require.InDelta(t, tc.want, got, 0)
		})
	}

	// Every whole number divides without noise: n / 100 is the plugin number
	// written with two decimal places.
	for n := 0; n <= 100; n++ {
		want, err := strconv.ParseFloat(fmt.Sprintf("%d.%02d", n/100, n%100), 64)
		require.NoError(t, err)
		require.InDelta(t, want, CustomToPlugin(float64(n)), 0, "custom number %d", n)
	}
}

func TestCustomFromPlugin(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		in        any
		want      float64
		wantExact bool
		wantOK    bool
	}{
		"tenth":          {in: 0.3, want: 30, wantExact: true, wantOK: true},
		"hundredth":      {in: 0.33, want: 33, wantExact: true, wantOK: true},
		"zero":           {in: 0, want: 0, wantExact: true, wantOK: true},
		"integer one":    {in: 1, want: 100, wantExact: true, wantOK: true},
		"within epsilon": {in: 0.33 + 1e-13, want: 33, wantExact: true, wantOK: true},
		"thousandth":     {in: 0.333, want: 33, wantOK: true},
		"division noise": {in: 0.33299999999999996, want: 33, wantOK: true},
		"rounds up":      {in: 0.996, want: 100, wantOK: true},
		"above 1":        {in: 1.5},
		"below 0":        {in: -0.1},
		"not a number":   {in: math.NaN()},
		"preset":         {in: "cost"},
		"missing":        {in: nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, exact, ok := CustomFromPlugin(tc.in)
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.wantExact, exact)
			require.InDelta(t, tc.want, got, 0)
		})
	}
}

func TestCustomFromMargin(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		tradeoff  string
		margin    any
		want      float64
		wantExact bool
		wantOK    bool
	}{
		"preset margin":               {tradeoff: "balanced", margin: 10.0},
		"preset margin as an integer": {tradeoff: "cost", margin: 20},
		"other margin":                {tradeoff: "balanced", margin: 15.0, want: 15, wantExact: true, wantOK: true},
		"margin of another preset":    {tradeoff: "balanced", margin: 0.0, want: 0, wantExact: true, wantOK: true},
		"no tradeoff":                 {tradeoff: "", margin: 10.0, want: 10, wantExact: true, wantOK: true},
		"half rounds up":              {tradeoff: "balanced", margin: 12.5, want: 13, wantOK: true},
		"rounds down":                 {tradeoff: "balanced", margin: 12.4, want: 12, wantOK: true},
		"above 100":                   {tradeoff: "balanced", margin: 120.0},
		"below 0":                     {tradeoff: "balanced", margin: -5.0},
		"margin that is not a number": {tradeoff: "balanced", margin: "ten"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, exact, ok := CustomFromMargin(tc.tradeoff, tc.margin)
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.wantExact, exact)
			require.InDelta(t, tc.want, got, 0)
		})
	}
}
