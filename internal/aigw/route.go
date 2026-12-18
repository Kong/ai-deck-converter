package aigw

import "gopkg.in/yaml.v3"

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

// routeAccessFields mirrors RouteAccess without its UnmarshalYAML, so the
// decoder can populate the current keys without recursing.
type routeAccessFields RouteAccess

// UnmarshalYAML decodes a RouteAccess and rejects identity_providers.
func (a *RouteAccess) UnmarshalYAML(node *yaml.Node) error {
	if err := rejectIdentityProviders(node); err != nil {
		return err
	}
	var fields routeAccessFields
	if err := node.Decode(&fields); err != nil {
		return err
	}
	*a = RouteAccess(fields)
	return nil
}
