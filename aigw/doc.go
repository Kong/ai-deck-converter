package aigw

import internal "github.com/Kong/ai-deck-converter/internal/aigw"

type (
	Document          = internal.Document
	Model             = internal.Model
	Capability        = internal.Capability
	Format            = internal.Format
	ModelConfig       = internal.ModelConfig
	ModelNameConfig   = internal.ModelNameConfig
	ModelAliasConfig  = internal.ModelSelectorConfig
	ModelRouteConfig  = internal.ModelRouteConfig
	Balancer          = internal.Balancer
	TargetModel       = internal.TargetModel
	TargetModelConfig = internal.TargetModelConfig
	Provider          = internal.Provider
	ProviderConfig    = internal.ProviderConfig
	ProviderAuth      = internal.ProviderAuth
	AuthHeader        = internal.AuthHeader
	AuthParam         = internal.AuthParam
	Policy            = internal.Policy
	CustomPolicy      = internal.CustomPolicy
	Route             = internal.Route
	RouteConfig       = internal.RouteConfig
	CIDRPort          = internal.CIDRPort
	Logging           = internal.Logging
	ACLs              = internal.ACLs
	Labels            = internal.Labels
	Consumer          = internal.Consumer
	ConsumerGroup     = internal.ConsumerGroup
	Credential        = internal.Credential
	AuthStrategy      = internal.AuthStrategy
	Datastore         = internal.Datastore
	MCPServer         = internal.MCPServer
	Agent             = internal.Agent
	Vault             = internal.Vault
	Certificate       = internal.Certificate
	CACertificate     = internal.CACertificate
	SNI               = internal.SNI
	BudgetStatus      = internal.BudgetStatus
)

func Parse(data []byte) (*Document, error) {
	return internal.Parse(data)
}
