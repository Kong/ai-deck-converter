package aimap

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMantlePathPrefix(t *testing.T) {
	for _, name := range []string{
		"google.gemma-4-31b", "google.gemma-4-e2b", "openai.gpt-5.4", "openai.gpt-5.6-cyber",
		"openai.gpt-daybreak-blue-5.6-sol", "openai.gpt-6-astra", "openai.gpt-6.1-sol",
		"xai.grok-4.3", "xai.grok-4.6",
	} {
		require.Equal(t, "/openai/v1", MantlePathPrefix(name), name)
	}
	for _, name := range []string{
		"google.gemma-3-4b-it", "openai.gpt-oss-120b", "openai.gpt-oss-safeguard-20b",
		"deepseek.v3.1", "minimax.minimax-m2.5", "mistral.devstral-09",
		"mistral.voxtral-small-24b-2507", "moonshotai.kimi-k2.5", "nvidia.nemotron-nano-9b-v2",
		"qwen.qwen3-coder-next", "zai.glm-4.7-flash",
	} {
		require.Equal(t, "/v1", MantlePathPrefix(name), name)
	}
	for _, name := range []string{"unknown.model", "anthropic.claude-3-5-sonnet", ""} {
		require.Equal(t, MantlePathPrefixAuto, MantlePathPrefix(name), name)
	}
}

func TestMantleSupports(t *testing.T) {
	var served []string
	for _, format := range []string{"openai", "anthropic", "bedrock", "gemini"} {
		for _, ce := range SectionEndpoints(format) {
			if MantleSupports(format, ce.Spec) {
				served = append(served, format+"-"+ce.Spec.RouteLabel)
			}
		}
	}
	require.ElementsMatch(t, []string{
		"openai-chat", "openai-responses", "openai-responses-lifecycle",
		"openai-files", "anthropic-messages",
	}, served)
}

func TestRoutePathsMantle(t *testing.T) {
	chat, _ := EndpointsFor("openai", "generate")
	agentic, _ := EndpointsFor("openai", "agentic")
	messages, _ := EndpointsFor("anthropic", "generate")
	bases := []string{"/a", "/b"}

	require.Equal(t, []string{
		"/a/chat/completions", "/a/v1/chat/completions", "/a/openai/v1/chat/completions",
		"/b/chat/completions", "/b/v1/chat/completions", "/b/openai/v1/chat/completions",
	}, MantleRoutePaths(bases, chat[0], "openai", true))
	require.Equal(t, []string{"/a/chat/completions", "/b/chat/completions"},
		RoutePaths(bases, chat[0]))
	require.Equal(t, []string{
		"~/a/responses/.+", "~/a/v1/responses/.+", "~/a/openai/v1/responses/.+",
	}, MantleRoutePaths([]string{"/a"}, agentic[1], "openai", true))
	require.Equal(t, []string{"/a/v1/messages"},
		MantleRoutePaths([]string{"/a"}, messages[0], "anthropic", true))
	require.Equal(t, []string{"/a"},
		MantleRoutePaths([]string{"/a"}, PassthroughEndpoint, "openai", true))
}

// A release below FeatureMantleStandardPath serves a mantle target under the
// two prefixes only. Its lifecycle route keeps the one regex path.
func TestRoutePathsMantleBelowGate(t *testing.T) {
	chat, _ := EndpointsFor("openai", "generate")
	agentic, _ := EndpointsFor("openai", "agentic")

	require.Equal(t, []string{
		"/a/v1/chat/completions", "/a/openai/v1/chat/completions",
		"/b/v1/chat/completions", "/b/openai/v1/chat/completions",
	}, MantleRoutePaths([]string{"/a", "/b"}, chat[0], "openai", false))
	require.Equal(t, []string{"~/a/responses/.+"},
		MantleRoutePaths([]string{"/a"}, agentic[1], "openai", false))
	require.False(t, MantleMultiPath("openai", agentic[1], false))
	require.True(t, MantleMultiPath("openai", agentic[1], true))
}
