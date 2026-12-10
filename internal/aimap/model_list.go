package aimap

import (
	"regexp"
	"slices"
	"strings"
)

// ModelListPlugin is the data plane plugin that serves a model list.
const ModelListPlugin = "ai-models-list"

// modelListSuffixes maps each list format to the path its clients ask for.
var modelListSuffixes = map[string]string{
	"openai":    "/models",
	"anthropic": "/v1/models",
}

// IsModelListFormat reports whether format has a model list.
func IsModelListFormat(format string) bool {
	_, ok := modelListSuffixes[format]
	return ok
}

// ModelListPath returns the Kong path of the format's list on base. The
// plugin ends the request. The path therefore matches the list path alone.
func ModelListPath(base, format string) string {
	path := RoutePath(base, EndpointSpec{PathSuffix: modelListSuffixes[format]})
	if strings.HasPrefix(path, "~") {
		return path + "/?$"
	}
	return AnchorPath(path)
}

// modelListProviders copies the one_of of model.provider in
// kong/llm/schemas/init.lua. The ai-models-list plugin reads the same list
// for config.models[].providers.
var modelListProviders = []string{
	"anthropic", "azure", "baseten", "bedrock", "cerebras", "cohere", "dashscope",
	"databricks", "deepseek", "fireworks", "gemini", "huggingface", "kimi", "llama2",
	"meta", "mistral", "ollama", "openai", "sagemaker", "togetherai", "typesafe",
	"vercel", "vllm", "xai",
}

// ListProvider returns the providers value of a target provider type. ok is
// false when the plugin schema rejects the value.
func ListProvider(providerType string) (value string, ok bool) {
	value = strings.ToLower(providerType)
	return value, slices.Contains(modelListProviders, value)
}

// UnlistedModelTag marks the ai-proxy-advanced plugins of a model that sets
// config.model.listed to false.
const UnlistedModelTag = "ai-gateway-model-unlisted"

// requestContextCEL matches the CEL variables that read the request. The
// ai-models-list plugin cannot judge them on a list request.
var requestContextCEL = regexp.MustCompile(`(^|[^.\w])((http|net|route|service)\.|kong\.ctx\.shared\b)`)

// ReadsRequestContext reports whether a CEL expression reads the request.
// The check is textual. A string literal can also match.
func ReadsRequestContext(expression string) bool {
	return requestContextCEL.MatchString(expression)
}
