package aimap

import "slices"

// AutoModeSafeguardPlugin is the plugin and policy type of the Claude Code
// auto mode check.
const AutoModeSafeguardPlugin = "ai-auto-mode-safeguard"

// Judge types of the ai-auto-mode-safeguard plugin. Each type has a settings
// record of the same name in the plugin config.
const (
	JudgeChat     = "chat"
	JudgeDecision = "decision"
)

// judgeRouteTypes holds the route type of the requests of each judge type.
var judgeRouteTypes = map[string]string{
	JudgeChat:     "llm/v1/chat",
	JudgeDecision: "llm/v1/decisions",
}

// decisionJudgeProviders copies DECISION_PROVIDERS of
// kong/llm/claude_code_safeguard/consts.lua.
var decisionJudgeProviders = []string{"openai"}

// JudgeSupports reports whether a judge of judgeType can send its requests to
// a target of providerType.
func JudgeSupports(judgeType, providerType string) bool {
	provider := PluginProvider(providerType)
	if judgeType == JudgeDecision && !slices.Contains(decisionJudgeProviders, provider) {
		return false
	}
	providers, ok := supportedRouteTypes[judgeRouteTypes[judgeType]]
	return !ok || slices.Contains(providers, provider)
}
