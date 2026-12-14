package aimap

import (
	"regexp"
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
