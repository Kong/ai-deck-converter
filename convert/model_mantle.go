package convert

import (
	"maps"
	"slices"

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
		if !mantle.mantlePaths || mantle.websocket || isResponsesLifecycle(mantle) {
			continue
		}
		for _, path := range mantle.mantleExtraPaths {
			for _, otherKey := range st.order {
				other := st.groups[otherKey]
				owners := sharedModels(mantle, other)
				if other == mantle || other.dropped || other.websocket || isResponsesLifecycle(other) ||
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

// dropLifecyclePaths removes from each lifecycle route the paths in kept. A
// lifecycle route has the paths of its create route. It must lose each path
// that its create route loses to another route.
func (c *Converter) dropLifecyclePaths(st *modelPass, kept map[string]*routeGroup) {
	for _, key := range st.order {
		lifecycle := st.groups[key]
		if !lifecycle.mantlePaths || !isResponsesLifecycle(lifecycle) {
			continue
		}
		for _, path := range slices.Sorted(maps.Keys(kept)) {
			other := kept[path]
			owners := sharedModels(lifecycle, other)
			if len(owners) == 0 || !slices.Contains(lifecycle.mantleExtraPaths, path) {
				continue
			}
			lifecycle.route.Paths = slices.DeleteFunc(lifecycle.route.Paths, func(p string) bool { return p == path })
			lifecycle.dropped = len(lifecycle.route.Paths) == 0
			for _, owner := range owners {
				c.warn(issueSource(kindModel, owner).at("formats"), BehaviorMayDiffer,
					"model %q: route %q keeps path %q. Route %q leaves out the path.",
					owner, other.route.Name, path, lifecycle.route.Name)
			}
		}
	}
}

// isResponsesLifecycle reports whether g is a Responses lifecycle route. It
// shares its paths with its create route. Their methods keep them apart.
func isResponsesLifecycle(g *routeGroup) bool {
	return slices.Contains(g.route.Tags, aimap.ResponsesLifecycleRouteTag)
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
