package convert

import (
	"fmt"
	"slices"

	"github.com/Kong/ai-deck-converter/internal/aigw"
	"github.com/Kong/ai-deck-converter/internal/aimap"
)

// classifierModelField is the policy config field that names the classifier
// model. The data plane has no such field.
const classifierModelField = "classifier_model"

// autoModeSafeguard holds the resolved plugin config of one policy. The
// config is nil when the policy cannot be converted.
type autoModeSafeguard struct {
	config     map[string]any
	classifier string
}

// autoModeSafeguardConfig changes the config of an ai-auto-mode-safeguard
// policy to the plugin config. The result is cached per policy, so each
// policy reports its issues once.
func (c *Converter) autoModeSafeguardConfig(
	p *aigw.Policy, config map[string]any,
) (map[string]any, string, bool) {
	if r, done := c.safeguards[p.Name]; done {
		return r.config, r.classifier, r.config != nil
	}
	config, classifier := c.resolveAutoModeSafeguard(p, config)
	c.safeguards[p.Name] = autoModeSafeguard{config: config, classifier: classifier}
	return config, classifier, config != nil
}

func (c *Converter) resolveAutoModeSafeguard(
	p *aigw.Policy, config map[string]any,
) (map[string]any, string) {
	src := issueSource(kindPolicy, p.Name)
	if !c.supports(aimap.FeatureAutoModeSafeguard) {
		c.reportUnsupported(src.at("type"), Error, aimap.FeatureAutoModeSafeguard, "policy type "+p.Type)
		return nil, ""
	}
	for _, key := range []string{"type", "llm"} {
		if _, set := config[key]; set {
			c.reportError(src.at("config."+key), ConfigFieldInvalid,
				"policy %q: config.%s comes from config.%s; the policy is omitted",
				p.Name, key, classifierModelField)
			return nil, ""
		}
	}
	config, _ = deepCopy(config).(map[string]any)
	if config == nil {
		config = map[string]any{}
	}
	raw, named := config[classifierModelField]
	delete(config, classifierModelField)
	name, _ := raw.(string)
	if named && name == "" {
		c.reportError(src.at("config."+classifierModelField), ConfigFieldInvalid,
			"policy %q: config.%s must name a model; the policy is omitted", p.Name, classifierModelField)
		return nil, ""
	}
	// Without a classifier model, the data plane judges with the session
	// model and its credential.
	judgeType := aimap.JudgeChat
	if name != "" {
		llm, t, ok := c.classifierLLM(src.at("config."+classifierModelField), p.Name, name)
		if !ok {
			return nil, ""
		}
		judgeType = t
		config["type"] = judgeType
		config["llm"] = llm
	}
	other := aimap.JudgeDecision
	if judgeType == aimap.JudgeDecision {
		other = aimap.JudgeChat
	}
	if _, set := config[other]; set {
		c.reportError(src.at("config."+other), ConfigFieldInvalid,
			"policy %q: a %s judge has no config.%s settings; the policy is omitted",
			p.Name, judgeType, other)
		return nil, ""
	}
	return config, name
}

// classifierLLM returns the llm record and the judge type of the classifier
// model name. The record holds the model and the stored credential of the
// only target of the model.
func (c *Converter) classifierLLM(
	src ConversionIssueSource, policy, name string,
) (map[string]any, string, bool) {
	invalid := func(format string, args ...any) (map[string]any, string, bool) {
		c.reportError(src, ConfigFieldInvalid, "policy %q: classifier model %q %s; the policy is omitted",
			policy, name, fmt.Sprintf(format, args...))
		return nil, "", false
	}
	m := c.sourceModel(name)
	if m == nil {
		c.reportError(src, UndefinedReference,
			"policy %q references unknown classifier model %q; the policy is omitted", policy, name)
		return nil, "", false
	}
	if !isModelType(m) {
		return invalid("is not a model")
	}
	if len(m.TargetModels) != 1 {
		return invalid("has %d targets, but a classifier model needs exactly one target", len(m.TargetModels))
	}
	judgeType, ok := judgeTypeFor(m)
	if !ok || isPassthrough(m) {
		return invalid("serves no format or capability that the check can use")
	}
	provider, providerType, problem := c.checkTarget(m, 0)
	if problem != nil {
		return invalid("has an unusable target: %s", problem.reason)
	}
	if !aimap.JudgeSupports(judgeType, providerType) {
		return invalid("has provider type %q, which a %s judge cannot use", providerType, judgeType)
	}
	if provider.TokenVault != nil || clientAuthOverride(provider) != nil {
		return invalid("takes its credential from the client")
	}
	tm := &m.TargetModels[0]
	model := map[string]any{
		"provider": aimap.PluginProvider(providerType),
		"name":     tm.Name,
	}
	if opts := mapOptions(
		c.supportedTargetOptions(tm.Config.Options), providerType, tm.Name, provider, false,
		c.minRuntimeVersion,
	); opts != nil {
		model["options"] = opts
	}
	llm := map[string]any{"model": model}
	// A classifier model never gets the credential of the developer.
	if auth := resolveAuth(provider, nil); auth != nil {
		llm["auth"] = auth
	}
	return llm, judgeType, true
}

// judgeTypeFor returns the judge type that the capabilities of m select. Only
// a model with the decisions capability alone is a decision model.
func judgeTypeFor(m *aigw.Model) (string, bool) {
	var caps []string
	for _, capability := range m.Capabilities {
		caps = append(caps, aimap.NormalizeCapability(capability)...)
	}
	switch {
	case len(caps) > 0 && !slices.ContainsFunc(caps, func(s string) bool { return s != "decisions" }):
		return aimap.JudgeDecision, true
	case slices.Contains(caps, "generate"), slices.Contains(caps, aimap.Wildcard):
		return aimap.JudgeChat, true
	}
	return "", false
}

// sourceModel returns the source model with name, or nil.
func (c *Converter) sourceModel(name string) *aigw.Model {
	for i := range c.src.Models {
		if c.src.Models[i].Name == name {
			return &c.src.Models[i]
		}
	}
	return nil
}
