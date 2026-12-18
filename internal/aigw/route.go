package aigw

// Route is a named route configuration that Models, MCP Servers, and Agents
// share with config.route.ref.
type Route struct {
	Name        string      `yaml:"name"`
	DisplayName string      `yaml:"display_name,omitempty"`
	Enabled     *bool       `yaml:"enabled,omitempty"`
	Labels      Labels      `yaml:"labels,omitempty"`
	Policies    []string    `yaml:"policies,omitempty"`
	Config      RouteConfig `yaml:"config"`
}
