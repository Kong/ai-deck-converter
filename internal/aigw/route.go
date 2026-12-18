package aigw

// Route is a named route configuration that Models, MCP Servers, and Agents
// share with config.route.ref.
type Route struct {
	Name        string      `yaml:"name"`
	DisplayName string      `yaml:"display_name,omitempty"`
	Enabled     *bool       `yaml:"enabled,omitempty"`
	Labels      Labels      `yaml:"labels,omitempty"`
	Policies    []string    `yaml:"policies,omitempty"`
	Access      RouteAccess `yaml:"access,omitempty"`
	Config      RouteConfig `yaml:"config"`
}

// RouteAccess is the access configuration that the entities of a Route share.
type RouteAccess struct {
	AuthStrategies []string `yaml:"auth_strategies,omitempty"`
}
