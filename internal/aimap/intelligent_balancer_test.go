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
		in     any
		want   float64
		wantOK bool
	}{
		"cost":           {in: "cost", want: 0.4, wantOK: true},
		"balanced":       {in: "balanced", want: 0.7, wantOK: true},
		"quality":        {in: "quality", want: 1, wantOK: true},
		"number":         {in: 0.25, want: 0.25, wantOK: true},
		"integer":        {in: 1, want: 1, wantOK: true},
		"unknown string": {in: "fast"},
		"below zero":     {in: -0.1},
		"above one":      {in: 2},
		"wrong type":     {in: true},
		"not a number":   {in: math.NaN()},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok := CostQualityTradeoffToPlugin(tc.in)
			require.Equal(t, tc.wantOK, ok)
			if tc.wantOK {
				require.InDelta(t, tc.want, got, 0)
			}
		})
	}

	require.Equal(t, "cost", CostQualityTradeoffFromPlugin(0.4))
	require.Equal(t, "balanced", CostQualityTradeoffFromPlugin(0.7))
	require.Equal(t, "quality", CostQualityTradeoffFromPlugin(1.0))
	require.InDelta(t, 0.25, CostQualityTradeoffFromPlugin(0.25), 0)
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

	cases := map[string]struct {
		in         any
		want       float64
		wantPreset string
		wantOK     bool
	}{
		"cost":           {in: "cost", want: 20, wantPreset: "cost", wantOK: true},
		"balanced":       {in: "balanced", want: 10, wantPreset: "balanced", wantOK: true},
		"quality":        {in: "quality", want: 0, wantPreset: "quality", wantOK: true},
		"low number":     {in: 0.1, want: 20, wantPreset: "cost", wantOK: true},
		"middle number":  {in: 0.7, want: 10, wantPreset: "balanced", wantOK: true},
		"high number":    {in: 0.9, want: 0, wantPreset: "quality", wantOK: true},
		"unknown string": {in: "fast"},
		"out of range":   {in: 2},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, preset, ok := PresetMargin(tc.in)
			require.Equal(t, tc.wantOK, ok)
			require.InDelta(t, tc.want, got, 0)
			require.Equal(t, tc.wantPreset, preset)
		})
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
		tradeoff  any
		margin    any
		want      float64
		wantExact bool
		wantOK    bool
	}{
		"preset margin":               {tradeoff: "balanced", margin: 10.0},
		"preset margin as an integer": {tradeoff: "cost", margin: 20},
		"other margin":                {tradeoff: "balanced", margin: 15.0, want: 15, wantExact: true, wantOK: true},
		"margin of another preset":    {tradeoff: "balanced", margin: 0.0, want: 0, wantExact: true, wantOK: true},
		"numeric tradeoff preset":     {tradeoff: 0.1, margin: 20.0},
		"no tradeoff":                 {tradeoff: nil, margin: 10.0, want: 10, wantExact: true, wantOK: true},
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
