package aigw

import "gopkg.in/yaml.v3"

// Model holds the configuration for a synchronous model or a provider API.
type Model struct {
	ID           string              `yaml:"id,omitempty"`
	Type         string              `yaml:"type,omitempty"`
	DisplayName  string              `yaml:"display_name,omitempty"`
	Name         string              `yaml:"name,omitempty"`
	Enabled      *bool               `yaml:"enabled,omitempty"`
	Capabilities []Capability        `yaml:"capabilities,omitempty"`
	Formats      []Format            `yaml:"formats,omitempty"`
	TargetModels []TargetModel       `yaml:"targets,omitempty"`
	Policies     []string            `yaml:"policies,omitempty"`
	Datastores   []ModelDatastoreRef `yaml:"datastores,omitempty"`
	Access       ModelAccess         `yaml:"access,omitempty"`
	Config       ModelConfig         `yaml:"config,omitempty"`
	Labels       Labels              `yaml:"labels,omitempty"`
}

// ModelDatastoreRef references a top-level datastore by name. Purpose records
// the model feature that uses the datastore: semantic-balancer (the default) or
// session-affinity. Path is reserved and not honored yet.
type ModelDatastoreRef struct {
	Name    string  `yaml:"name"`
	Purpose string  `yaml:"purpose,omitempty"`
	Path    *string `yaml:"path,omitempty"`
}

// ModelAccess is the access-control configuration for a Model: auth strategies
// gating the model's route, plus consumer/group ACLs.
type ModelAccess struct {
	AuthStrategies []string `yaml:"auth_strategies,omitempty"`
	ACLs           ACLs     `yaml:"acls,omitempty"`
}

// modelAccessFields mirrors ModelAccess without its UnmarshalYAML, so the
// decoder can populate the current keys without recursing.
type modelAccessFields ModelAccess

// UnmarshalYAML decodes a ModelAccess and rejects identity_providers.
func (a *ModelAccess) UnmarshalYAML(node *yaml.Node) error {
	if err := rejectIdentityProviders(node); err != nil {
		return err
	}
	var fields modelAccessFields
	if err := node.Decode(&fields); err != nil {
		return err
	}
	*a = ModelAccess(fields)
	return nil
}

// Capability is a capability supported by a model.
type Capability = string

// Format is a request/response format supported by a model.
type Format struct {
	Type string `yaml:"type,omitempty"` // anthropic|bedrock|cohere|gemini|huggingface|openai
}

// ModelConfig holds routing, logging, and load-balancing configuration.
type ModelConfig struct {
	Route              ModelRouteConfig `yaml:"route,omitempty"`
	Logging            *Logging         `yaml:"logging,omitempty"`
	ResponseStreaming  string           `yaml:"response_streaming,omitempty"`
	MaxRequestBodySize *int             `yaml:"max_request_body_size,omitempty"`
	Model              ModelNameConfig  `yaml:"model,omitempty"`
	Proxy              *ProxyConfig     `yaml:"proxy,omitempty"`
	Balancer           *Balancer        `yaml:"balancer,omitempty"`
	// Listed false keeps the model off every model list.
	Listed *bool `yaml:"listed,omitempty"`
}

// ModelNameConfig configures how the request model name is interpreted.
type ModelNameConfig struct {
	NameHeader *bool `yaml:"name_header,omitempty"`
}

// ModelSelectorConfig is the model selector configuration.
type ModelSelectorConfig struct {
	// Values carries the alias. When no source override is set, the endpoint
	// format/capability default determines the selector source.
	Values []string                  `yaml:"values,omitempty"`
	Body   ModelBodySelectorConfig   `yaml:"body,omitempty"`
	Header ModelHeaderSelectorConfig `yaml:"header,omitempty"`
	Path   ModelPathSelectorConfig   `yaml:"path,omitempty"`
}

type ModelBodySelectorConfig struct {
	BodyParam string `yaml:"body_param,omitempty"`
}

type ModelHeaderSelectorConfig struct {
	HeaderParam string `yaml:"header_param,omitempty"`
}

type ModelPathSelectorConfig struct {
	PathParam string `yaml:"path_param,omitempty"`
}

type ModelRouteConfig struct {
	Ref                     string              `yaml:"ref,omitempty"`
	Name                    string              `yaml:"name,omitempty"`
	Paths                   []string            `yaml:"paths,omitempty"`
	Hosts                   []string            `yaml:"hosts,omitempty"`
	Methods                 []string            `yaml:"methods,omitempty"`
	Model                   ModelSelectorConfig `yaml:"model,omitempty"`
	Protocols               []string            `yaml:"protocols,omitempty"`
	Headers                 map[string][]string `yaml:"headers,omitempty"`
	SNIs                    []string            `yaml:"snis,omitempty"`
	Sources                 []CIDRPort          `yaml:"sources,omitempty"`
	Destinations            []CIDRPort          `yaml:"destinations,omitempty"`
	StripPath               *bool               `yaml:"strip_path,omitempty"`
	PreserveHost            *bool               `yaml:"preserve_host,omitempty"`
	HTTPSRedirectStatusCode *int                `yaml:"https_redirect_status_code,omitempty"`
	RegexPriority           *int                `yaml:"regex_priority,omitempty"`
	PathHandling            string              `yaml:"path_handling,omitempty"`
	RequestBuffering        *bool               `yaml:"request_buffering,omitempty"`
	ResponseBuffering       *bool               `yaml:"response_buffering,omitempty"`
	Tags                    []string            `yaml:"tags,omitempty"`
}

// Balancer is the model load-balancer config, discriminated by `algorithm`.
// Algorithm-specific tuning fields are retained in Fields for passthrough into
// the ai-proxy-advanced config.balancer block.
type Balancer struct {
	Algorithm string
	Fields    map[string]any
}

// UnmarshalYAML splits the balancer into its algorithm discriminator and the
// remaining tuning fields.
func (b *Balancer) UnmarshalYAML(node *yaml.Node) error {
	var m map[string]any
	if err := node.Decode(&m); err != nil {
		return err
	}
	if algo, ok := m["algorithm"].(string); ok {
		b.Algorithm = algo
		delete(m, "algorithm")
	}
	b.Fields = m
	return nil
}

// MarshalYAML re-merges the algorithm discriminator with the tuning fields
// (inverse of UnmarshalYAML, used by the reverse converter).
func (b Balancer) MarshalYAML() (any, error) {
	m := make(map[string]any, len(b.Fields)+1)
	for k, v := range b.Fields {
		m[k] = v
	}
	if b.Algorithm != "" {
		m["algorithm"] = b.Algorithm
	}
	return m, nil
}
