package revert

import (
	"slices"

	"github.com/Kong/ai-deck-converter/internal/aigw"
	"github.com/Kong/ai-deck-converter/internal/aimap"
	"github.com/Kong/ai-deck-converter/internal/kong"
	"gopkg.in/yaml.v3"
)

// routeSet collects the Routes that the reverted entities share.
type routeSet struct {
	r      *Reverter
	order  []string
	byName map[string]aigw.Route
}

// revertRoutes makes a Route of each Kong route tag. Each entity with
// the tag gets config.route.ref instead of the route fields.
func (r *Reverter) revertRoutes() error {
	s := &routeSet{r: r, byName: map[string]aigw.Route{}}
	for i := range r.out.Models {
		m := &r.out.Models[i]
		rc := &m.Config.Route
		name, rest := aimap.DecodeRoute(rc.Tags)
		if name == "" {
			continue
		}
		rc.Tags = nilIfEmpty(rest)
		selector := rc.Model
		lifted := *rc
		lifted.Model = aigw.ModelSelectorConfig{}
		cfg := routeConfigOf(lifted)
		ok, err := s.claim(name, cfg, "model", m.Name)
		if err != nil {
			return err
		}
		if ok {
			*rc = aigw.ModelRouteConfig{Ref: name, Model: selector}
		}
	}
	for i := range r.out.MCPServers {
		m := &r.out.MCPServers[i]
		if err := s.revertEntity(&m.Config.Route, "mcp server", m.Name); err != nil {
			return err
		}
	}
	for i := range r.out.Agents {
		a := &r.out.Agents[i]
		if err := s.revertEntity(&a.Config.Route, "agent", a.Name); err != nil {
			return err
		}
	}
	s.write()
	s.writePolicies()
	return nil
}

// liftRoutePolicies removes the plugins with a route policy tag from the
// Kong routes. It keeps the plugins of the first Kong route of each Route.
func (r *Reverter) liftRoutePolicies() {
	r.routePolicies = map[string][]kong.Plugin{}
	owner := map[string]string{}
	take := func(kongRoute string, plugins []kong.Plugin) []kong.Plugin {
		return slices.DeleteFunc(slices.Clone(plugins), func(p kong.Plugin) bool {
			name, _ := aimap.DecodeRoutePolicy(p.Tags)
			if name == "" {
				return false
			}
			if first, ok := owner[name]; !ok || first == kongRoute {
				owner[name] = kongRoute
				r.routePolicies[name] = append(r.routePolicies[name], p)
			}
			return true
		})
	}
	for i := range r.src.Services {
		for j := range r.src.Services[i].Routes {
			rt := &r.src.Services[i].Routes[j]
			rt.Plugins = take(rt.Name, rt.Plugins)
		}
	}
	for i := range r.src.Routes {
		rt := &r.src.Routes[i]
		rt.Plugins = take(rt.Name, rt.Plugins)
	}
	r.src.Plugins = slices.DeleteFunc(slices.Clone(r.src.Plugins), func(p kong.Plugin) bool {
		if p.Route == nil {
			return false
		}
		name, _ := aimap.DecodeRoutePolicy(p.Tags)
		if name == "" {
			return false
		}
		kongRoute := string(*p.Route)
		if first, ok := owner[name]; !ok || first == kongRoute {
			owner[name] = kongRoute
			r.routePolicies[name] = append(r.routePolicies[name], p)
		}
		return true
	})
}

// writePolicies sets the policies and auth strategies of each reverted Route.
func (s *routeSet) writePolicies() {
	for i := range s.r.out.Routes {
		route := &s.r.out.Routes[i]
		for _, p := range s.r.routePolicies[route.Name] {
			if authPluginNames[p.Name] {
				isModelRoute := slices.ContainsFunc(s.r.out.Models, func(m aigw.Model) bool {
					return m.Config.Route.Ref == route.Name
				})
				if p.Name == "openid-connect" && !isModelRoute {
					p.Config = withoutHiddenAccessTokenHeader(p.Config)
				}
				ref := s.r.registerAuthStrategy(p, p.Name).Name
				if !slices.Contains(route.Access.AuthStrategies, ref) {
					route.Access.AuthStrategies = append(route.Access.AuthStrategies, ref)
				}
				continue
			}
			route.Policies = append(route.Policies, s.r.registerPolicy(p, false).Name)
		}
	}
}

func (s *routeSet) revertEntity(rc *aigw.RouteConfig, kind, entity string) error {
	name, rest := aimap.DecodeRoute(rc.Tags)
	if name == "" {
		return nil
	}
	rc.Tags = nilIfEmpty(rest)
	ok, err := s.claim(name, *rc, kind, entity)
	if err != nil {
		return err
	}
	if ok {
		*rc = aigw.RouteConfig{Ref: name}
	}
	return nil
}

// claim records cfg as the config of the Route name. The first entity of a
// Route sets it. It returns false and warns when a later entity differs, so
// the entity keeps its fields.
func (s *routeSet) claim(name string, cfg aigw.RouteConfig, kind, entity string) (bool, error) {
	route, seen := s.byName[name]
	if !seen {
		s.byName[name] = aigw.Route{Name: name, Config: cfg}
		s.order = append(s.order, name)
		return true, nil
	}
	if sameYAML(route.Config, cfg) {
		return true, nil
	}
	err := s.r.warn("%s %q: the Kong route has the tag for route %q, but its matchers differ from the "+
		"earlier entity of this route. The route fields stay on the %s.", kind, entity, name, kind)
	return false, err
}

// write sets the Routes of the output in the order of the decK file.
func (s *routeSet) write() {
	position := s.r.routeTagOrder()
	slices.SortStableFunc(s.order, func(a, b string) int { return position[a] - position[b] })
	for _, name := range s.order {
		s.r.out.Routes = append(s.r.out.Routes, s.byName[name])
	}
}

// routeTagOrder maps each Route name to the place where its tag first appears
// in the decK file.
func (r *Reverter) routeTagOrder() map[string]int {
	position := map[string]int{}
	add := func(tags []string) {
		if name, _ := aimap.DecodeRoute(tags); name != "" {
			if _, ok := position[name]; !ok {
				position[name] = len(position)
			}
		}
	}
	for _, svc := range r.src.Services {
		for _, rt := range svc.Routes {
			add(rt.Tags)
		}
	}
	for _, rt := range r.src.Routes {
		add(rt.Tags)
	}
	return position
}

// routeConfigOf changes a lifted model route into a route config.
func routeConfigOf(m aigw.ModelRouteConfig) aigw.RouteConfig {
	return aigw.RouteConfig{
		Name: m.Name, Paths: m.Paths, Hosts: m.Hosts, Methods: m.Methods, Protocols: m.Protocols,
		Headers: m.Headers, SNIs: m.SNIs, Sources: m.Sources, Destinations: m.Destinations,
		StripPath: m.StripPath, PreserveHost: m.PreserveHost,
		HTTPSRedirectStatusCode: m.HTTPSRedirectStatusCode, RegexPriority: m.RegexPriority,
		PathHandling: m.PathHandling, RequestBuffering: m.RequestBuffering,
		ResponseBuffering: m.ResponseBuffering, Tags: m.Tags,
	}
}

func sameYAML(a, b any) bool {
	x, errA := yaml.Marshal(a)
	y, errB := yaml.Marshal(b)
	return errA == nil && errB == nil && string(x) == string(y)
}

func nilIfEmpty(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	return tags
}
