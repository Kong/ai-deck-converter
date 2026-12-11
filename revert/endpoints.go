package revert

import (
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/Kong/ai-deck-converter/internal/aimap"
)

// endpointMatch is one resolved (capability, spec) pair for a route/target.
type endpointMatch struct {
	capability string
	spec       aimap.EndpointSpec
	secondary  bool // spec is one of the capability's Secondary endpoints
	// ties holds the other capabilities whose spec is equal to spec. No
	// signal tells them apart from capability.
	ties []string
}

// specRegexes caches compiled Go regexes for the regex endpoint specs, keyed by
// PathSuffix. Kong uses PCRE-style named groups ("(?<name>"); Go wants "(?P<name>".
var specRegexes = struct {
	sync.Mutex
	m map[string]*regexp.Regexp
}{m: map[string]*regexp.Regexp{}}

func specRegex(suffix string) *regexp.Regexp {
	specRegexes.Lock()
	defer specRegexes.Unlock()
	if re, ok := specRegexes.m[suffix]; ok {
		return re
	}
	re, err := regexp.Compile("^" + strings.ReplaceAll(suffix, "(?<", "(?P<") + "$")
	if err != nil {
		re = nil // unmatchable; pathMatch falls back to literal-prefix only
	}
	specRegexes.m[suffix] = re
	return re
}

// resolveEndpoint recovers the (capability, spec) a route/target was generated
// from, trying progressively weaker signals:
//  1. all specs in the section whose RouteType matches the target's route_type;
//  2. narrowed by the conventional "{section}-{RouteLabel}" route name;
//  3. narrowed by the plugin's genai_category;
//  4. narrowed by matching the route path against the spec's path shape.
//
// A filter only applies when it leaves at least one candidate, so generic
// configs that break one convention still resolve via the others.
func resolveEndpoint(section, routeType, genaiCategory, routeName, routePath string) (endpointMatch, bool) {
	// A lifecycle spec has the paths and route type of its create spec.
	// Only the converter makes a lifecycle route.
	caps := slices.DeleteFunc(aimap.SectionEndpoints(section), func(ce aimap.CapabilityEndpoint) bool {
		return aimap.IsLifecycleEndpoint(ce.Spec)
	})
	var cands []endpointMatch
	for _, ce := range caps {
		if ce.Spec.RouteType == routeType {
			cands = append(cands, endpointMatch{capability: ce.Capability, spec: ce.Spec, secondary: ce.Secondary})
		}
	}
	if len(cands) == 0 {
		// Generic configs may carry a route_type the table doesn't use for
		// this section; fall back to specs positively identified by the
		// conventional route name or by the path shape.
		for _, ce := range caps {
			byName := routeName == section+"-"+ce.Spec.RouteLabel ||
				strings.HasSuffix(routeName, "-"+ce.Spec.RouteLabel)
			_, byPath := basePathFor(routePath, ce.Spec)
			if byName || byPath {
				cands = append(cands, endpointMatch{capability: ce.Capability, spec: ce.Spec, secondary: ce.Secondary})
			}
		}
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].capability < cands[j].capability })

	narrow := func(keep func(endpointMatch) bool) {
		if len(cands) <= 1 {
			return
		}
		var kept []endpointMatch
		for _, c := range cands {
			if keep(c) {
				kept = append(kept, c)
			}
		}
		if len(kept) > 0 {
			cands = kept
		}
	}

	narrow(func(c endpointMatch) bool {
		return routeName == section+"-"+c.spec.RouteLabel ||
			strings.HasSuffix(routeName, "-"+c.spec.RouteLabel)
	})
	if genaiCategory != "" {
		narrow(func(c endpointMatch) bool { return c.spec.GenaiCategory == genaiCategory })
	}
	narrow(func(c endpointMatch) bool {
		_, ok := basePathFor(routePath, c.spec)
		return ok
	})

	if len(cands) == 0 {
		return endpointMatch{}, false
	}
	match := cands[0]
	for _, c := range cands[1:] {
		if c.capability != match.capability && reflect.DeepEqual(c.spec, match.spec) &&
			!slices.Contains(match.ties, c.capability) {
			match.ties = append(match.ties, c.capability)
		}
	}
	return match, true
}

// isDefaultBasePath reports whether a recovered base path is the converter's
// default. aimap.RoutePath trims a trailing slash off the base, so a root base
// path ("/") comes back from basePathFor as ""; both spellings mean the same
// thing and neither needs to be written back out as an explicit path.
func isDefaultBasePath(base string) bool {
	return base == "" || base == aimap.DefaultBasePath
}

// basePathFor recovers the base path a route path was built from, given the
// spec it serves (the inverse of aimap.RoutePath). Returns ok=false when the
// path does not look like it was built from the spec.
func basePathFor(path string, spec aimap.EndpointSpec) (string, bool) {
	if strings.HasPrefix(path, "~") {
		if !spec.IsRegex {
			// A regex base path ("~...") carrying a non-regex endpoint suffix:
			// the forward direction appended the suffix directly, keeping the
			// marker. Recover the regex base with its marker intact so a re-
			// conversion reproduces the same route.
			if base, ok := strings.CutSuffix(path, spec.PathSuffix); ok {
				return base, true
			}
			return "", false
		}
		body := strings.TrimPrefix(path, "~")
		// Exact converter shape first: base + "/" + suffix.
		if base, ok := strings.CutSuffix(body, "/"+spec.PathSuffix); ok {
			return base, true
		}
		// Generic shape: locate the literal head of the suffix regex, then
		// verify the tail matches the full suffix pattern.
		lit := spec.PathSuffix
		if i := strings.IndexAny(lit, "([\\"); i >= 0 {
			lit = lit[:i]
		}
		idx := strings.Index(body, "/"+lit)
		if idx < 0 {
			return "", false
		}
		re := specRegex(spec.PathSuffix)
		if re == nil || !re.MatchString(body[idx+1:]) {
			return "", false
		}
		return body[:idx], true
	}
	if spec.IsRegex {
		return "", false
	}
	if base, ok := strings.CutSuffix(path, spec.PathSuffix); ok {
		return base, true
	}
	return "", false
}
