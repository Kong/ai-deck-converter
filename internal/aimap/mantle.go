package aimap

import (
	"slices"
	"strings"
)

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

// legacyMantlePathPrefixes are the prefixes below FeatureMantleStandardPath.
// Those releases do not serve a mantle target on the standard path.
var legacyMantlePathPrefixes = []string{"/v1", "/openai/v1"}

func mantlePathPrefixes(standardPath bool) []string {
	if standardPath {
		return MantlePathPrefixes
	}
	return legacyMantlePathPrefixes
}

// MantleMultiPath reports whether a route that carries a mantle target serves
// spec in format under every mantle path prefix. standardPath is
// FeatureMantleStandardPath. Only a release with it serves a lifecycle route
// under the prefixes.
func MantleMultiPath(format string, spec EndpointSpec, standardPath bool) bool {
	if format != "openai" || spec.PathSuffix == "" || spec.RouteType == PassthroughRouteType {
		return false
	}
	return !spec.IsRegex || (standardPath && IsLifecycleEndpoint(spec))
}

// MantlePathSuffixes returns the path suffixes of spec in format on a route
// that carries a mantle target.
func MantlePathSuffixes(format string, spec EndpointSpec, standardPath bool) []string {
	if !MantleMultiPath(format, spec, standardPath) {
		return []string{spec.PathSuffix}
	}
	prefixes := mantlePathPrefixes(standardPath)
	suffixes := make([]string, len(prefixes))
	for i, prefix := range prefixes {
		// A regex suffix has no leading slash. RoutePath adds it.
		if spec.IsRegex && prefix != "" {
			prefix = strings.TrimPrefix(prefix, "/") + "/"
		}
		suffixes[i] = prefix + spec.PathSuffix
	}
	return suffixes
}

// RoutePaths returns the route paths of spec under each base, in base order.
func RoutePaths(bases []string, spec EndpointSpec) []string {
	return routePaths(bases, spec, []string{spec.PathSuffix})
}

// MantleRoutePaths returns the paths of a route that carries a mantle target.
// The route has one path for each mantle path suffix.
func MantleRoutePaths(bases []string, spec EndpointSpec, format string, standardPath bool) []string {
	return routePaths(bases, spec, MantlePathSuffixes(format, spec, standardPath))
}

// routePaths keeps the first of equal paths. A base and a longer base of the
// same route give the same path under different prefixes.
func routePaths(bases []string, spec EndpointSpec, suffixes []string) []string {
	var paths []string
	for _, base := range bases {
		for _, suffix := range suffixes {
			s := spec
			s.PathSuffix = suffix
			if path := RoutePath(base, s); !slices.Contains(paths, path) {
				paths = append(paths, path)
			}
		}
	}
	return paths
}
