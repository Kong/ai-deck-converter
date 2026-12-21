package aimap

import (
	"fmt"
	"regexp"
	"strconv"
)

// Version is an AI Gateway minor release, for example 2.1.
type Version struct {
	Major int
	Minor int
}

// SupportFloor is the oldest AI Gateway release that the converter supports.
var SupportFloor = mustVersion("2.0")

// LatestVersion is the newest AI Gateway release that the converter knows.
var LatestVersion = mustVersion("2.5")

// versionPattern is the pattern of the Konnect min_runtime_version field. It
// also rejects leading zeros, so each version has one spelling.
var versionPattern = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)$`)

// ParseVersion parses a MAJOR.MINOR version.
func ParseVersion(s string) (Version, error) {
	parts := versionPattern.FindStringSubmatch(s)
	if parts == nil {
		return Version{}, fmt.Errorf("version %q is not in the form MAJOR.MINOR, for example %q", s, "2.1")
	}
	major, err := strconv.Atoi(parts[1])
	if err != nil {
		return Version{}, fmt.Errorf("version %q: %w", s, err)
	}
	minor, err := strconv.Atoi(parts[2])
	if err != nil {
		return Version{}, fmt.Errorf("version %q: %w", s, err)
	}
	return Version{Major: major, Minor: minor}, nil
}

// mustVersion parses s as a MAJOR.MINOR version. It panics on an invalid s,
// so callers must only use it on a literal known at compile time.
func mustVersion(s string) Version {
	v, err := ParseVersion(s)
	if err != nil {
		panic(err)
	}
	return v
}

func (v Version) String() string {
	return fmt.Sprintf("%d.%d", v.Major, v.Minor)
}

// Less reports whether v is an older release than o.
func (v Version) Less(o Version) bool {
	if v.Major != o.Major {
		return v.Major < o.Major
	}
	return v.Minor < o.Minor
}

// Feature names an output of the converter that some AI Gateway releases do
// not accept.
type Feature string

// Features with a minimum AI Gateway release.
const (
	FeatureTargetCostList             Feature = "target-cost-list"
	FeaturePolicyCondition            Feature = "policy-condition"
	FeaturePolicyExpressions          Feature = "policy-expressions"
	FeatureMCPUpstreamProtocolVersion Feature = "mcp-upstream-protocol-version"
	FeatureACLWhen                    Feature = "acl-when"
	FeaturePassthroughFormat          Feature = "passthrough-format"
	FeatureTypesafe                   Feature = "typesafe"
	FeatureDecisionsCapability        Feature = "decisions-capability"
	FeatureSkillsCapability           Feature = "skills-capability"
	FeatureOpenAIDecisions            Feature = "openai-decisions"
	FeatureFailoverHTTPCodes          Feature = "failover-http-codes"
	FeatureBedrockVPCEndpoint         Feature = "bedrock-vpc-endpoint"
	FeatureBedrockEndpointType        Feature = "bedrock-endpoint-type"
	FeatureMCPTokenVault              Feature = "mcp-token-vault" //nolint:gosec // a feature name, not a credential
	FeatureKongInference              Feature = "kong-inference"
	FeatureProviderTokenVault         Feature = "provider-token-vault"
	FeatureTokenVaultWS               Feature = "token-vault-ws" //nolint:gosec // a feature name, not a credential
	FeatureMCPRateLimiting            Feature = "mcp-rate-limiting"
	FeatureMCPACLWhen                 Feature = "mcp-acl-when"
	FeatureGeminiAgenticCapability    Feature = "gemini-agentic-capability"
	FeatureBedrockRuntimeResponses    Feature = "bedrock-runtime-responses"
	FeatureBaseten                    Feature = "baseten"
	FeatureFireworks                  Feature = "fireworks"
	FeatureTogetherai                 Feature = "togetherai"
	FeatureSagemaker                  Feature = "sagemaker"
	FeatureAuthStrategyTokenVault     Feature = "auth-strategy-token-vault"
	FeatureMeta                       Feature = "meta"
	FeatureAgentTargets               Feature = "agent-targets"
	FeaturePrincipalsCache            Feature = "principals-cache"
	// FeatureProviderBodySize gives a model without max_request_body_size the
	// limit of its providers. Older releases keep the plugin default.
	FeatureProviderBodySize Feature = "provider-body-size"
	// FeatureGeminiEndpointDerivation adds api_endpoint below its release.
	// The data plane derives the host from location_id from then on.
	FeatureGeminiEndpointDerivation Feature = "gemini-endpoint-derivation"
	FeatureMCPTargets               Feature = "mcp-targets"
	// FeatureOIDCProtectedResourceMetadata is the openid-connect plugin field
	// protected_resource_metadata. It is a plugin schema gate, not an API field.
	FeatureOIDCProtectedResourceMetadata Feature = "oidc-protected-resource-metadata"
	// FeatureSanitizerAllWithCredentials is an ai-sanitizer anonymize list
	// that holds "all" and "credentials". Older data planes drop
	// "credentials" from it. See CollapseSanitizerAnonymize.
	//nolint:gosec // a feature name, not a credential
	FeatureSanitizerAllWithCredentials Feature = "sanitizer-all-with-credentials"
	// FeatureClonedPlugins is the cloned_plugins entity. A cloned plugin is the
	// only way to run one instance of a plugin at another priority, because Kong
	// has no per-instance priority.
	FeatureClonedPlugins Feature = "cloned-plugins"
	// FeatureSessionAffinity is the model field config.balancer.session_affinity.
	// It becomes the ai-proxy-advanced field conversation_state.
	FeatureSessionAffinity Feature = "session-affinity"
	// FeatureIntelligentBalancer is the model balancer algorithm intelligent.
	FeatureIntelligentBalancer Feature = "intelligent-balancer"
	// FeatureHTTPAgentUpstreamAuth is the signing of an http agent request by
	// ai-a2a-proxy. Older releases only sign A2A requests.
	FeatureHTTPAgentUpstreamAuth Feature = "http-agent-upstream-auth"
	// FeatureBudgetStatus is the ai-proxy-advanced route_type llm/v1/budgets.
	FeatureBudgetStatus Feature = "budget-status"
	// FeatureModelLists is the ai-models-list plugin and the model field
	// config.model.listed.
	FeatureModelLists Feature = "model-lists"
	// FeatureMantleStandardPath gives a route with a mantle target the standard
	// path next to the /v1 and /openai/v1 paths. An older release serves a
	// mantle target under the two prefixes only. Such a target then also needs
	// its own route, apart from the runtime targets of its model.
	FeatureMantleStandardPath Feature = "mantle-standard-path"
	// FeatureMCPSinglePassConversion keeps the key-auth values of a
	// conversion-listener. Tool calls are single-pass from 2.2. The 2.4 gate
	// keeps the output for an older min_runtime_version.
	//nolint:gosec // a feature name, not a credential
	FeatureMCPSinglePassConversion Feature = "mcp-single-pass-conversion"
	// FeatureAutoModeSafeguard is the ai-auto-mode-safeguard policy type.
	FeatureAutoModeSafeguard Feature = "auto-mode-safeguard"
)

// featureSince maps each feature to its first AI Gateway release. The source
// is the x-min-runtime-version annotations of the Konnect AI Gateway API spec.
var featureSince = map[Feature]Version{
	FeatureTargetCostList:                mustVersion("2.1"),
	FeatureHTTPAgentUpstreamAuth:         mustVersion("2.1"),
	FeaturePolicyCondition:               mustVersion("2.1"),
	FeaturePolicyExpressions:             mustVersion("2.3"),
	FeatureMCPUpstreamProtocolVersion:    mustVersion("2.1"),
	FeatureACLWhen:                       mustVersion("2.2"),
	FeaturePassthroughFormat:             mustVersion("2.2"),
	FeatureTypesafe:                      mustVersion("2.2"),
	FeatureDecisionsCapability:           mustVersion("2.2"),
	FeatureSkillsCapability:              mustVersion("2.2"),
	FeatureFailoverHTTPCodes:             mustVersion("2.3"),
	FeatureBedrockVPCEndpoint:            mustVersion("2.3"),
	FeatureBedrockEndpointType:           mustVersion("2.3"),
	FeatureMCPTokenVault:                 mustVersion("2.3"),
	FeatureKongInference:                 mustVersion("2.5"),
	FeatureProviderTokenVault:            mustVersion("2.3"),
	FeatureTokenVaultWS:                  mustVersion("2.4"),
	FeatureMCPRateLimiting:               mustVersion("2.3"),
	FeatureMCPACLWhen:                    mustVersion("2.3"),
	FeatureGeminiAgenticCapability:       mustVersion("2.3"),
	FeatureGeminiEndpointDerivation:      mustVersion("2.4"),
	FeatureBedrockRuntimeResponses:       mustVersion("2.3"),
	FeatureBaseten:                       mustVersion("2.3"),
	FeatureFireworks:                     mustVersion("2.4"),
	FeatureTogetherai:                    mustVersion("2.4"),
	FeatureSagemaker:                     mustVersion("2.1"),
	FeatureAuthStrategyTokenVault:        mustVersion("2.3"),
	FeatureAgentTargets:                  mustVersion("2.4"),
	FeaturePrincipalsCache:               mustVersion("2.4"),
	FeatureProviderBodySize:              mustVersion("2.4"),
	FeatureMCPTargets:                    mustVersion("2.4"),
	FeatureOIDCProtectedResourceMetadata: mustVersion("2.3"),
	FeatureSanitizerAllWithCredentials:   mustVersion("2.3"),
	FeatureClonedPlugins:                 mustVersion("2.1"),
	FeatureSessionAffinity:               mustVersion("2.4"),
	FeatureIntelligentBalancer:           mustVersion("2.4"),
	FeatureMeta:                          mustVersion("2.4"),
	FeatureOpenAIDecisions:               mustVersion("2.4"),
	FeatureBudgetStatus:                  mustVersion("2.4"),
	FeatureModelLists:                    mustVersion("2.4"),
	FeatureMantleStandardPath:            mustVersion("2.4"),
	FeatureMCPSinglePassConversion:       mustVersion("2.4"),
	FeatureAutoModeSafeguard:             mustVersion("2.5"),
}

// Since returns the first AI Gateway release that has f. It panics for an
// unknown feature, because that is a converter bug.
func Since(f Feature) Version {
	v, ok := featureSince[f]
	if !ok {
		panic(fmt.Sprintf("aimap: feature %q has no minimum version", f))
	}
	return v
}

// Supports reports whether release v has feature f.
func Supports(f Feature, v Version) bool {
	return !v.Less(Since(f))
}

// TargetCostListKeys are the target-config keys that FeatureTargetCostList
// gates.
var TargetCostListKeys = []string{"input_cost_list", "output_cost_list", "cache_read_cost_list"}

// BedrockEndpointTypeKeys are the target-config keys that
// FeatureBedrockEndpointType gates. Older data planes reject each key.
var BedrockEndpointTypeKeys = []string{"endpoint_type", "mantle_openai_path_prefix"}

// FailoverHTTPCodes are the failover_criteria values that
// FeatureFailoverHTTPCodes gates.
var FailoverHTTPCodes = map[string]bool{
	"http_400": true, "http_401": true, "http_402": true, "http_405": true,
	"http_408": true, "http_409": true, "http_413": true, "http_415": true,
	"http_422": true, "http_522": true, "http_529": true, "http_5xx": true,
}

const (
	// TypesafeProviderType is the provider type that FeatureTypesafe gates.
	TypesafeProviderType = "typesafe"
	// BasetenProviderType is the provider type that FeatureBaseten gates.
	BasetenProviderType = "baseten"
	// FireworksProviderType is the provider type that FeatureFireworks gates.
	FireworksProviderType = "fireworks"
	// TogetheraiProviderType is the provider type that FeatureTogetherai gates.
	TogetheraiProviderType = "togetherai"
	// SagemakerProviderType is the provider type that FeatureSagemaker gates.
	SagemakerProviderType = "sagemaker"
	// MetaProviderType is the provider type that FeatureMeta gates.
	MetaProviderType = "meta"
)

var formatFeatures = map[string]Feature{
	PassthroughFormat:    FeaturePassthroughFormat,
	TypesafeProviderType: FeatureTypesafe,
}

// FormatFeature returns the feature that gates the model format.
func FormatFeature(format string) (Feature, bool) {
	f, ok := formatFeatures[format]
	return f, ok
}

var providerFeatures = map[string]Feature{
	TypesafeProviderType:   FeatureTypesafe,
	BasetenProviderType:    FeatureBaseten,
	FireworksProviderType:  FeatureFireworks,
	KongInferenceProvider:  FeatureKongInference,
	SagemakerProviderType:  FeatureSagemaker,
	MetaProviderType:       FeatureMeta,
	TogetheraiProviderType: FeatureTogetherai,
}

// ProviderFeature returns the feature that gates the provider type.
func ProviderFeature(providerType string) (Feature, bool) {
	f, ok := providerFeatures[providerType]
	return f, ok
}

// capabilityFeatures gates a capability in every section.
var capabilityFeatures = map[string]Feature{
	"decisions": FeatureDecisionsCapability,
	"skills":    FeatureSkillsCapability,
}

// sectionCapabilityFeatures gates a capability in one section.
// Bedrock and OpenAI also serve "agentic", but neither needs the gate: both
// shipped it before this feature existed.
var sectionCapabilityFeatures = map[string]Feature{
	"gemini/agentic":   FeatureGeminiAgenticCapability,
	"openai/decisions": FeatureOpenAIDecisions,
}

// gatedEndpoints gates one endpoint of a capability that shipped later than
// the capability itself. The key is "<section>/<route label>".
var gatedEndpoints = map[string]Feature{
	"bedrock/responses": FeatureBedrockRuntimeResponses,
}

// EndpointFeature returns the feature that gates one endpoint of a section.
// An endpoint with no gate is served by every release the section is.
func EndpointFeature(section, routeLabel string) (Feature, bool) {
	f, ok := gatedEndpoints[section+"/"+routeLabel]
	return f, ok
}

// CapabilityFeature returns the feature that gates the canonical capability
// in the given endpoint section (aimap.SectionFor).
func CapabilityFeature(section, capability string) (Feature, bool) {
	if f, ok := sectionCapabilityFeatures[section+"/"+capability]; ok {
		return f, true
	}
	f, ok := capabilityFeatures[capability]
	return f, ok
}
