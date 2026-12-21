package aigw

import "gopkg.in/yaml.v3"

// KongInferenceProvider is the Kong Inference provider type.
const KongInferenceProvider = "kong-inference"

// KongStargateLaunchRegion is the default Kong Inference region.
const KongStargateLaunchRegion = "us"

// Provider is an AI Gateway provider (an upstream LLM provider with auth). It is
// not emitted as a standalone Kong entity; its type and auth are folded into each
// ai-proxy-advanced target that references it by name.
type Provider struct {
	Type        string         `yaml:"type,omitempty"`
	DisplayName string         `yaml:"display_name,omitempty"`
	Name        string         `yaml:"name,omitempty"`
	Labels      Labels         `yaml:"labels,omitempty"`
	Config      ProviderConfig `yaml:"config,omitempty"`
	Datastores  []DatastoreRef `yaml:"datastores,omitempty"`
	// TokenVault lowers into a token-vault-exchange plugin on each model that
	// targets this provider.
	TokenVault *TokenVaultConfig `yaml:"token_vault,omitempty"`
}

// UnmarshalYAML reads config.region only for Kong Inference providers.
func (p *Provider) UnmarshalYAML(node *yaml.Node) error {
	type providerFields Provider
	var fields providerFields
	if err := node.Decode(&fields); err != nil {
		return err
	}
	if fields.Type == KongInferenceProvider {
		var stargate struct {
			Config struct {
				Region yaml.Node `yaml:"region"`
			} `yaml:"config"`
		}
		if err := node.Decode(&stargate); err != nil {
			return err
		}
		fields.Config.Region = KongStargateLaunchRegion
		if stargate.Config.Region.Kind != 0 {
			fields.Config.Region = ""
			if err := stargate.Config.Region.Decode(&fields.Config.Region); err != nil {
				return err
			}
		}
	}
	*p = Provider(fields)
	return nil
}

// ProviderConfig holds the provider auth plus provider-specific top-level fields.
type ProviderConfig struct {
	Region    string        `yaml:"-"`
	Auth      ProviderAuth  `yaml:"auth,omitempty"`
	Instance  string        `yaml:"instance,omitempty"`   // azure (azure-openai)
	Service   string        `yaml:"service,omitempty"`    // azure (azure-openai | azure-foundry)
	Foundry   *AzureFoundry `yaml:"foundry,omitempty"`    // azure (azure-foundry)
	ProjectID string        `yaml:"project_id,omitempty"` // gemini
}

// AzureFoundry is the endpoint configuration for Azure AI Foundry hosted models
// (used when the azure provider's Service is "azure-foundry").
type AzureFoundry struct {
	Resource string `yaml:"resource,omitempty"`
	Domain   string `yaml:"domain,omitempty"`
}

// UnmarshalYAML decodes a ProviderConfig and tolerates the flattened auth form
// (`config: {type: basic, headers: [...]}` with no `auth:` wrapper) by reading
// the auth fields directly off config when `config.auth` is absent.
func (c *ProviderConfig) UnmarshalYAML(node *yaml.Node) error {
	type rawConfig ProviderConfig
	var rc rawConfig
	if err := node.Decode(&rc); err != nil {
		return err
	}
	*c = ProviderConfig(rc)
	if c.Auth.isEmpty() {
		var flat ProviderAuth
		if err := node.Decode(&flat); err == nil {
			c.Auth = flat
		}
	}
	return nil
}

// MarshalYAML preserves config.region in Kong Inference output.
func (c ProviderConfig) MarshalYAML() (any, error) {
	type configFields ProviderConfig
	return struct {
		Region       string `yaml:"region,omitempty"`
		configFields `yaml:",inline"`
	}{
		Region:       c.Region,
		configFields: configFields(c),
	}, nil
}

// ProviderAuth is the union of all provider auth variants (basic/aws/azure/gcp).
// The variants have non-overlapping field names, so a single superset struct
// decodes any of them; Type selects which fields are meaningful.
type ProviderAuth struct {
	Type    string       `yaml:"type,omitempty"`
	Headers []AuthHeader `yaml:"headers,omitempty"` // basic
	Params  []AuthParam  `yaml:"params,omitempty"`  // basic

	// aws
	AccessKeyID     string `yaml:"access_key_id,omitempty"`
	SecretAccessKey string `yaml:"secret_access_key,omitempty"`
	AWSSessionToken string `yaml:"aws_session_token,omitempty"`
	AssumeRoleARN   string `yaml:"assume_role_arn,omitempty"`
	RoleSessionName string `yaml:"role_session_name,omitempty"`
	STSEndpointURL  string `yaml:"sts_endpoint_url,omitempty"`
	BatchRoleARN    string `yaml:"batch_role_arn,omitempty"`

	// azure
	ClientID           string `yaml:"client_id,omitempty"`
	ClientSecret       string `yaml:"client_secret,omitempty"`
	TenantID           string `yaml:"tenant_id,omitempty"`
	UseManagedIdentity *bool  `yaml:"use_managed_identity,omitempty"`

	// gcp
	ServiceAccountJSON         string                         `yaml:"service_account_json,omitempty"`
	MetadataURL                string                         `yaml:"metadata_url,omitempty"`
	OAuthTokenURL              string                         `yaml:"oauth_token_url,omitempty"`
	UseGCPServiceAccount       *bool                          `yaml:"use_gcp_service_account,omitempty"`
	WorkloadIdentityFederation *GCPWorkloadIdentityFederation `yaml:"workload_identity_federation,omitempty"`

	// aws (bedrock/sagemaker) — temporary IAM session token
	SessionToken string `yaml:"session_token,omitempty"`
}

// GCPWorkloadIdentityFederation holds auth configuration for GCP providers using Workload Identity Federation.
type GCPWorkloadIdentityFederation struct {
	Source   string `yaml:"source,omitempty"` // maps to gcp_workload_identity_federation_source in plugin config
	AuthJSON string `yaml:"auth_json,omitempty"`

	// aws-iam federated auth configuration
	AWSAccessKeyID     string `yaml:"aws_access_key_id,omitempty"`
	AWSSecretAccessKey string `yaml:"aws_secret_access_key,omitempty"`
	AWSSessionToken    string `yaml:"aws_session_token,omitempty"`
	AWSRegion          string `yaml:"aws_region,omitempty"`
	AWSAssumeRoleARN   string `yaml:"aws_assume_role_arn,omitempty"`
	AWSRoleSessionName string `yaml:"aws_role_session_name,omitempty"`
	AWSSTSEndpointURL  string `yaml:"aws_sts_endpoint_url,omitempty"`
}

// isEmpty reports whether no auth was decoded (used to detect the flattened form).
func (a ProviderAuth) isEmpty() bool {
	return a.Type == "" && len(a.Headers) == 0 && len(a.Params) == 0 &&
		a.AccessKeyID == "" && a.SecretAccessKey == "" && a.SessionToken == "" && a.AWSSessionToken == "" &&
		a.AssumeRoleARN == "" && a.RoleSessionName == "" && a.STSEndpointURL == "" && a.BatchRoleARN == "" &&
		a.ClientID == "" && a.ClientSecret == "" && a.TenantID == "" && a.UseManagedIdentity == nil &&
		a.ServiceAccountJSON == "" && a.MetadataURL == "" && a.OAuthTokenURL == "" &&
		a.UseGCPServiceAccount == nil && a.WorkloadIdentityFederation == nil
}

// AuthHeader is a single auth header (maxItems 1 in the schema).
type AuthHeader struct {
	Name  string `yaml:"name,omitempty"`
	Value string `yaml:"value,omitempty"`
}

// AuthParam is a single auth query/body param (maxItems 1 in the schema).
type AuthParam struct {
	Name     string `yaml:"name,omitempty"`
	Value    string `yaml:"value,omitempty"`
	Location string `yaml:"location,omitempty"` // body | query
}

// HasAuth reports if the provider config has authentication.
func (c ProviderConfig) HasAuth() bool {
	return !c.Auth.isEmpty()
}
