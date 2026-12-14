package convert

import (
	"maps"
	"slices"
	"strings"

	"github.com/Kong/ai-deck-converter/internal/aimap"
	"github.com/Kong/ai-deck-converter/internal/kong"
)

// resolveMantlePathCollisions gives each mantle path that another route of
// the same model also has to one route only. Kong sends a request on a
// duplicate path to only one of the routes. Routes of different models keep
// their paths, and warnRoutingConflicts reports them.
func (c *Converter) resolveMantlePathCollisions(st *modelPass) {
	// kept maps each mantle path that another route keeps to that route.
	kept := map[string]*routeGroup{}
	for _, key := range st.order {
		mantle := st.groups[key]
		if !mantle.mantlePaths || mantle.websocket {
			continue
		}
		// A prefixed path can equal the standard path of a longer base.
		// The clone keeps the list stable while the loop deletes from it.
		for _, path := range slices.Clone(mantle.route.Paths) {
			for _, otherKey := range st.order {
				other := st.groups[otherKey]
				owners := sharedModels(mantle, other)
				if other == mantle || other.dropped || other.websocket ||
					len(owners) == 0 || !slices.Contains(other.route.Paths, path) {
					continue
				}
				if mantleRouteCovers(mantle, other) {
					other.route.Paths = slices.DeleteFunc(other.route.Paths, func(p string) bool { return p == path })
					other.dropped = len(other.route.Paths) == 0
					for _, owner := range owners {
						c.warn(issueSource(kindModel, owner).at("formats"), BehaviorMayDiffer,
							"model %q: route %q and route %q both have path %q. "+
								"Route %q serves its targets on this path in the openai format. "+
								"Route %q leaves out the path.",
							owner, mantle.route.Name, other.route.Name, path, mantle.route.Name, other.route.Name)
					}
					continue
				}
				mantle.route.Paths = slices.DeleteFunc(mantle.route.Paths, func(p string) bool { return p == path })
				kept[path] = other
				for _, owner := range owners {
					c.warn(issueSource(kindModel, owner).at("formats"), BehaviorMayDiffer,
						"model %q: route %q and route %q both have path %q. "+
							"Route %q has targets or methods that route %q does not serve. "+
							"Route %q keeps the path, and route %q leaves it out.",
						owner, mantle.route.Name, other.route.Name, path,
						other.route.Name, mantle.route.Name, other.route.Name, mantle.route.Name)
				}
				break
			}
		}
	}
	c.dropLifecyclePaths(st, kept)
	st.guardPlugins = slices.DeleteFunc(st.guardPlugins, func(p kong.Plugin) bool {
		return p.Route != nil && slices.ContainsFunc(st.order, func(key string) bool {
			g := st.groups[key]
			return g.dropped && g.route.Name == string(*p.Route)
		})
	})
}

// dropLifecyclePaths removes the lifecycle path under each path in kept. The
// route that keeps a path also serves its sub-paths. A lifecycle regex path
// would get those requests first.
func (c *Converter) dropLifecyclePaths(st *modelPass, kept map[string]*routeGroup) {
	for _, key := range st.order {
		lifecycle := st.groups[key]
		if !lifecycle.mantlePaths || !slices.Contains(lifecycle.route.Tags, aimap.ResponsesLifecycleRouteTag) {
			continue
		}
		for _, path := range slices.Sorted(maps.Keys(kept)) {
			other := kept[path]
			owners := sharedModels(lifecycle, other)
			sub := "~" + strings.TrimPrefix(path, "~") + "/.+"
			if len(owners) == 0 || !slices.Contains(lifecycle.route.Paths, sub) {
				continue
			}
			lifecycle.route.Paths = slices.DeleteFunc(lifecycle.route.Paths, func(p string) bool { return p == sub })
			for _, owner := range owners {
				c.warn(issueSource(kindModel, owner).at("formats"), BehaviorMayDiffer,
					"model %q: route %q keeps path %q and its sub-paths. Route %q leaves out path %q.",
					owner, other.route.Name, path, lifecycle.route.Name, sub)
			}
		}
	}
}

// sharedModels returns the models of a that are also on b.
func sharedModels(a, b *routeGroup) []string {
	var shared []string
	for _, m := range a.models {
		if slices.Contains(b.models, m) {
			shared = append(shared, m)
		}
	}
	return shared
}

// mantleRouteCovers reports whether mantle serves every target and method of
// other.
func mantleRouteCovers(mantle, other *routeGroup) bool {
	served := map[sourceTarget]bool{}
	for _, pg := range mantle.proxies {
		for _, ts := range pg.targetSources {
			served[targetIdentity(ts)] = true
		}
	}
	for _, pg := range other.proxies {
		for _, ts := range pg.targetSources {
			if !served[targetIdentity(ts)] {
				return false
			}
		}
	}
	for _, method := range other.route.Methods {
		if !slices.Contains(mantle.route.Methods, method) {
			return false
		}
	}
	return true
}

// sourceTarget names one target of a source model.
type sourceTarget struct {
	model string
	index int
}

func targetIdentity(ts kong.TargetSource) sourceTarget {
	return sourceTarget{ts.ModelName, ts.ModelTargetIndex}
}
