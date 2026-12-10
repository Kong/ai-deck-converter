package aigw

import "gopkg.in/yaml.v3"

// Document is the input envelope grouping AI Gateway entities by kind. This is
// the file format the converter consumes; each top-level key holds a list of
// the corresponding entity. Credentials are nested under their Consumer.
type Document struct {
	Models         []Model         `yaml:"models,omitempty"`
	ModelProviders []Provider      `yaml:"model_providers,omitempty"`
	Routes         []Route         `yaml:"routes,omitempty"`
	MCPServers     []MCPServer     `yaml:"mcp_servers,omitempty"`
	Agents         []Agent         `yaml:"agents,omitempty"`
	Policies       []Policy        `yaml:"policies,omitempty"`
	CustomPolicies []CustomPolicy  `yaml:"custom_policies,omitempty"`
	Datastores     []Datastore     `yaml:"datastores,omitempty"`
	AuthStrategies []AuthStrategy  `yaml:"auth_strategies,omitempty"`
	Consumers      []Consumer      `yaml:"consumers,omitempty"`
	ConsumerGroups []ConsumerGroup `yaml:"consumer_groups,omitempty"`
	Vaults         []Vault         `yaml:"vaults,omitempty"`
	CACertificates []CACertificate `yaml:"ca_certificates,omitempty"`
	Certificates   []Certificate   `yaml:"certificates,omitempty"`
	SNIs           []SNI           `yaml:"snis,omitempty"`
	BudgetStatus   *BudgetStatus   `yaml:"budget_status,omitempty"`
}

// documentFields mirrors Document without its UnmarshalYAML, so the decoder
// can populate the current keys without recursing.
type documentFields Document

// UnmarshalYAML decodes a Document and rejects identity_providers.
func (d *Document) UnmarshalYAML(value *yaml.Node) error {
	if err := rejectIdentityProviders(value); err != nil {
		return err
	}
	var fields documentFields
	if err := value.Decode(&fields); err != nil {
		return err
	}
	*d = Document(fields)
	return nil
}

// Parse decodes an AI Gateway entity-model document from YAML bytes.
func Parse(data []byte) (*Document, error) {
	var doc Document
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	return &doc, nil
}
