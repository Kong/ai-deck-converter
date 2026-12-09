package aimap

import "strings"

// MantlePathPrefixAuto is the mantle_openai_path_prefix value for a model
// that has no fixed base path.
const MantlePathPrefixAuto = "auto_detect"

// mantlePathRules are checked in order. The first matching name prefix wins.
var mantlePathRules = []struct{ namePrefix, pathPrefix string }{
	{"google.gemma-4-", "/openai/v1"},
	{"google.gemma-3-", "/v1"},
	{"openai.gpt-oss", "/v1"},
	{"openai.gpt-", "/openai/v1"},
	{"xai.", "/openai/v1"},
	{"deepseek.", "/v1"},
	{"minimax.", "/v1"},
	{"mistral.", "/v1"},
	{"moonshotai.", "/v1"},
	{"nvidia.", "/v1"},
	{"qwen.", "/v1"},
	{"zai.", "/v1"},
}

// MantlePathPrefix returns the mantle_openai_path_prefix value for a backend
// model name. Unmatched models get MantlePathPrefixAuto.
func MantlePathPrefix(modelName string) string {
	for _, r := range mantlePathRules {
		if strings.HasPrefix(modelName, r.namePrefix) {
			return r.pathPrefix
		}
	}
	return MantlePathPrefixAuto
}

// BedrockEndpointTypeMantle is the endpoint_type value of a bedrock target
// that uses the bedrock-mantle endpoint.
const BedrockEndpointTypeMantle = "mantle"

// mantleRouteTypes replaces the bedrock row of the data plane route type
// table for a mantle target.
var mantleRouteTypes = map[string]bool{
	"llm/v1/chat":        true,
	"llm/v1/responses":   true,
	"llm/v1/files":       true,
	PassthroughRouteType: true,
}

// MantleSupports reports whether the data plane accepts a mantle target on
// spec in format.
func MantleSupports(format string, spec EndpointSpec) bool {
	return (format == "openai" || format == "anthropic") && mantleRouteTypes[spec.RouteType]
}

// MantlePathPrefixes are the path prefixes of a route that a mantle target
// serves in the openai format. The empty prefix gives the standard path.
var MantlePathPrefixes = []string{"", "/v1", "/openai/v1"}

// MantleMultiPath reports whether a route that carries a mantle target serves
// spec in format under every prefix of MantlePathPrefixes.
func MantleMultiPath(format string, spec EndpointSpec) bool {
	return format == "openai" && spec.PathSuffix != "" && spec.RouteType != PassthroughRouteType &&
		(!spec.IsRegex || IsLifecycleEndpoint(spec))
}

// MantlePathSuffixes returns the path suffixes of spec in format on a route
// that carries a mantle target.
func MantlePathSuffixes(format string, spec EndpointSpec) []string {
	if !MantleMultiPath(format, spec) {
		return []string{spec.PathSuffix}
	}
	suffixes := make([]string, len(MantlePathPrefixes))
	for i, prefix := range MantlePathPrefixes {
		// A regex suffix has no leading slash. RoutePath adds it.
		if spec.IsRegex && prefix != "" {
			prefix = strings.TrimPrefix(prefix, "/") + "/"
		}
		suffixes[i] = prefix + spec.PathSuffix
	}
	return suffixes
}

// RoutePaths returns the route paths of spec under each base, in base order.
// A mantle route has one path for each mantle path suffix.
func RoutePaths(bases []string, spec EndpointSpec, format string, mantle bool) []string {
	suffixes := []string{spec.PathSuffix}
	if mantle {
		suffixes = MantlePathSuffixes(format, spec)
	}
	var paths []string
	for _, base := range bases {
		for _, suffix := range suffixes {
			s := spec
			s.PathSuffix = suffix
			paths = append(paths, RoutePath(base, s))
		}
	}
	return paths
}
