package aimap

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLabelsTagsRoundTrip(t *testing.T) {
	labels := map[string]string{"env": "prod", "team": "ai-platform"}

	for _, prefix := range []string{"", "aigw/"} {
		tags := LabelsToTags(labels, prefix)
		got, rest := TagsToLabels(tags, prefix)
		require.Equal(t, labels, got, "prefix %q: round trip", prefix)
		require.Empty(t, rest, "prefix %q: unexpected unconverted tags", prefix)
	}
}

func TestTagsToLabelsSkipsForeignTags(t *testing.T) {
	labels, rest := TagsToLabels([]string{"aigw/env:prod", "no-separator", "other/x:y"}, "aigw/")
	require.Equal(t, map[string]string{"env": "prod"}, labels)
	require.Equal(t, []string{"no-separator", "other/x:y"}, rest)
}

func TestRouteTagRoundTrip(t *testing.T) {
	tag := EncodeRoute("public-llm")
	require.Equal(t, "ai-gateway-route:public-llm", tag)
	require.True(t, IsRouteTag(tag))

	name, rest := DecodeRoute([]string{"a", tag, "b"})
	require.Equal(t, "public-llm", name)
	require.Equal(t, []string{"a", "b"}, rest)

	name, rest = DecodeRoute([]string{"a"})
	require.Empty(t, name)
	require.Equal(t, []string{"a"}, rest)
}

func TestRoutePolicyTagRoundTrip(t *testing.T) {
	tag := EncodeRoutePolicy("public-llm")
	require.Equal(t, "ai-gateway-route-policy:public-llm", tag)
	require.False(t, IsRouteTag(tag))

	name, rest := DecodeRoutePolicy([]string{"a", tag, "b"})
	require.Equal(t, "public-llm", name)
	require.Equal(t, []string{"a", "b"}, rest)

	name, rest = DecodeRoutePolicy([]string{EncodeRoute("public-llm")})
	require.Empty(t, name)
	require.Len(t, rest, 1)
}
