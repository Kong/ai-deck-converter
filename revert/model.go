package revert

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/Kong/ai-deck-converter/internal/aigw"
	"github.com/Kong/ai-deck-converter/internal/aimap"
	"github.com/Kong/ai-deck-converter/internal/kong"
)

// modelGroup accumulates one AI Gateway Model across the routes/targets that
// share its model_alias (or, alias-less, its route).
type modelGroup struct {
	model       aigw.Model
	caps        []string
	capsSeen    map[string]bool
	targetsSeen map[string]bool
	aliasless   bool   // no model_alias on the targets; name is provisional
	routeName   string // route the group was created from (for warnings)
	// firstRoute is the acc.routes value of the route that made the group.
	firstRoute int
	// split is true when the group shares its ai-models entry with the
	// group of familyKey.
	split     bool
	familyKey string
	// proxyConfig holds the modelProxyKeys values of the group's first
	// ai-proxy-advanced plugin.
	proxyConfig map[string]any
	// alias is the ai-models entry name that the targets of g use.
	alias string
	// hasEntry is true when an ai-models entry has the name of g.
	hasEntry bool
	// routeMethods maps the default methods of an endpoint to the methods of
	// the routes of g that use it.
	routeMethods map[string][]string
	// mergedFKs are the model FKs of other ai-proxy-advanced plugins folded
	// into this group (see mergeableAliasFKs): distinct aliases of the one
	// underlying model produced by route.model.values fan-out. Guard plugins
	// scoped to any of these FKs belong to this model too.
	mergedFKs []string
	// capsUntied holds the capabilities that a route without a tie gives.
	// capTies holds the tie sets that each other capability came from.
	capsUntied map[string]bool
	capTies    map[string][][]string
	// statsSet, payloadsSet, and headerSet are true once a supporting
	// endpoint gave the value. A forced value never becomes a model value.
	statsSet, payloadsSet, headerSet bool
	// statsForced and payloadsForced are true when an endpoint forced the
	// value. With no supporting endpoint, the value stays unset.
	statsForced, payloadsForced bool
	// wsProtocols holds the protocols of the WebSocket routes of g. They stay
	// out of the route key. Routes of both transports then group together.
	wsProtocols []string
	// hasHTTPRoute is true when g has a route that is not a WebSocket route.
	hasHTTPRoute bool
}

// targetFingerprint returns a stable dedup key for a reconstructed target
// model. Every field of TargetModel/TargetModelConfig is exported and
// json.Marshal sorts map keys, so structurally identical targets fingerprint
// identically. On the (unreachable in practice) marshal error the rendered
// struct is used, which at worst keeps a duplicate rather than dropping a
// distinct target.
func targetFingerprint(tm aigw.TargetModel) string {
	b, err := json.Marshal(tm)
	if err != nil {
		return fmt.Sprintf("%+v", tm)
	}
	return string(b)
}

// modelAcc collects model groups in first-seen order.
type modelAcc struct {
	groups map[string]*modelGroup
	order  []string
	// splits maps a group key to the keys of the groups that share its model
	// FK or alias on routes with another route config.
	splits map[string][]string
	// routes counts the model routes seen so far.
	routes int
	// routeGroups holds, for each model route, its groups in plugin order.
	routeGroups [][]*modelGroup
}

// accumulateModelRoute folds a route's ai-proxy-advanced plugins into the model
// accumulator. A route may carry several such plugins (one per type "model"
// entity, each scoped to the route and its ai-model); each plugin's targets land
// in the group keyed by the plugin's model FK (or, FK-less, by model_alias or
// route). Mirrors (in reverse) the per-model proxy split in convert.convertModels.
func (r *Reverter) accumulateModelRoute(acc *modelAcc, rt *kong.Route, plugins []kong.Plugin) error {
	if hasTag(rt.Tags, aimap.VideoLifecycleRouteTag) ||
		hasTag(rt.Tags, aimap.ResponsesLifecycleRouteTag) {
		return nil
	}
	acc.routes++
	acc.routeGroups = append(acc.routeGroups, nil)
	var path string
	if len(rt.Paths) > 0 {
		path = rt.Paths[0]
	}
	// The key-auth header carries the credential the exchange must read. The
	// plugin default Authorization Bearer does not match it. The derivation is
	// empty for a plugin that reads no header key. A route may carry one
	// exchange plugin per model, each scoped by its model FK, so every plugin
	// is checked and the warning names the model it belongs to.
	keyAuth := findPlugin(plugins, "key-auth")
	for _, tvx := range findPlugins(plugins, "token-vault-exchange") {
		if keyAuth == nil || !aimap.TokenVaultPluginNeedsInbound(tvx.Config) {
			continue
		}
		loc := aimap.TokenVaultInboundFromKeyAuth(keyAuth.Config)
		if loc == nil {
			continue
		}
		if tvx.Model != nil {
			if err := r.warn("model route %q: the token-vault-exchange plugin of model %q has no "+
				"credential.inbound; the key-auth plugin reads the key from header %q, but the data "+
				"plane reads the inbound credential from Authorization: Bearer, which key-auth does not use",
				rt.Name, string(*tvx.Model), loc.Name); err != nil {
				return err
			}
			continue
		}
		if err := r.warn("model route %q: the key-auth plugin reads the key from header %q, "+
			"but the token-vault-exchange plugin has no credential.inbound; the data plane reads the "+
			"inbound credential from Authorization: Bearer, which key-auth does not use",
			rt.Name, loc.Name); err != nil {
			return err
		}
	}

	// Partition guard plugins: those carrying a model FK belong to that specific
	// model; FK-less guards apply route-wide (every model on the route).
	var routeGuards []kong.Plugin
	modelGuards := map[string][]kong.Plugin{}
	for _, p := range plugins {
		if aiPluginNames[p.Name] {
			continue
		}
		if p.Model != nil {
			modelGuards[string(*p.Model)] = append(modelGuards[string(*p.Model)], p)
		} else {
			routeGuards = append(routeGuards, p)
		}
	}
	routeRefs, routeACLs, routeIDPRefs := r.modelPolicyRefs(routeGuards)

	// The route's ai-model-selector (if any) determines which Route.Model field
	// an alias round-trips into. config.sources compacts one entry per distinct
	// selector shape, but the target does not identify its originating entry;
	// entries are therefore assigned to model groups in encounter order and
	// cycled when several models share one shape.
	selector := findPlugin(plugins, "ai-model-selector")
	entries := selectorSourceEntries(selector)
	entryIdx := 0
	nextEntry := func() map[string]any {
		if len(entries) == 0 {
			return nil
		}
		entry := entries[entryIdx%len(entries)]
		entryIdx++
		return entry
	}

	routeProxies, redirect := r.mergeableAliasFKs(findPlugins(plugins, "ai-proxy-advanced"))
	mantleRoute := slices.ContainsFunc(routeProxies, hasMantleTarget)
	if err := r.warnSharedRouteFKs(rt, routeProxies); err != nil {
		return err
	}

	for _, proxy := range routeProxies {
		cfg := proxy.Config
		llmFormat := getStr(cfg, "llm_format")
		if llmFormat == "" {
			llmFormat = aimap.DefaultLLMFormat
		}
		if allTargetsPassthrough(cfg) {
			// llm_format still names the wire format the passthrough targets serve, but
			// the model that produced them declared the passthrough format; recovering
			// llm_format here would lower back to real route_types.
			llmFormat = aimap.PassthroughFormat
		}
		genai := getStr(cfg, "genai_category")
		fkName := ""
		if proxy.Model != nil {
			fkName = string(*proxy.Model)
		}
		// groupFK is fkName, redirected to its equivalence class's canonical FK
		// when this plugin is one of several identical-except-alias copies of
		// one route.model.values fan-out (see mergeableAliasFKs). modelGuards
		// below stays keyed by the original fkName: each copy's own guard
		// plugins must still be found and folded in (finalizeModels also visits
		// every merged FK for the same reason).
		groupFK := fkName
		if canon, ok := redirect[fkName]; ok {
			groupFK = canon
		}
		// A realtime plugin has no model FK. Its tag names the ai-models entry.
		realtimeModel, _ := aimap.DecodeRealtimeModel(proxy.Tags)
		if groupFK == "" && realtimeModel != "" {
			groupFK = realtimeModel
		}

		// Guard refs for this plugin's model: route-wide guards plus any scoped to
		// this model FK.
		refs, acls, idpRefs := routeRefs, routeACLs, routeIDPRefs
		if fkName != "" {
			mRefs, mACLs, mIDPRefs := r.modelPolicyRefs(modelGuards[fkName])
			if len(mRefs) > 0 || !mACLs.IsEmpty() || len(mIDPRefs) > 0 {
				refs = append(append([]string{}, routeRefs...), mRefs...)
				if !mACLs.IsEmpty() {
					acls = mACLs
				}
				idpRefs = append(append([]string{}, routeIDPRefs...), mIDPRefs...)
			}
		}

		targets := getSlice(cfg, "targets")
		if len(targets) == 0 {
			if err := r.warn("route %q: ai-proxy-advanced has no targets; nothing to convert", rt.Name); err != nil {
				return err
			}
			continue
		}

		for _, raw := range targets {
			target, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			modelMap := getMap(target, "model")
			alias := getStr(modelMap, "model_alias")
			routeType := getStr(target, "route_type")
			providerType := aimap.GatewayProvider(getStr(modelMap, "provider"))
			section := aimap.SectionFor(llmFormat, providerType)

			var capability string
			var bases []string
			var spec *aimap.EndpointSpec
			var ties []string
			if routeType == aimap.PassthroughRouteType {
				// A passthrough route is the model's base path itself and serves no
				// capability of its own (see aimap.PassthroughEndpoint).
				bases = rt.Paths
				spec = &aimap.PassthroughEndpoint
			} else if match, ok := resolveEndpoint(section, routeType, genai, rt.Name, path); ok {
				capability = match.capability
				spec = &match.spec
				ties = match.ties
				suffixes := []aimap.EndpointSpec{match.spec}
				// A mantle target gives every target of its route the mantle paths.
				// Revert has no min runtime version, so it reads the paths of
				// every release.
				if mantleRoute {
					suffixes = suffixes[:0]
					for _, suffix := range aimap.MantlePathSuffixes(llmFormat, match.spec, true) {
						mantleSpec := match.spec
						mantleSpec.PathSuffix = suffix
						suffixes = append(suffixes, mantleSpec)
					}
					slices.SortStableFunc(suffixes, func(a, b aimap.EndpointSpec) int {
						return len(b.PathSuffix) - len(a.PathSuffix)
					})
				}
				for _, p := range rt.Paths {
					if b, ok := routeBase(rt, p, suffixes, match.spec, llmFormat); ok {
						if !slices.Contains(bases, b) {
							bases = append(bases, b)
						}
					}
				}
			} else if routeType == "llm/v1/chat" {
				capability = "generate"
				if err := r.warn(
					"route %q: cannot resolve capability for route_type %q in section %q; defaulting to generate",
					rt.Name, routeType, section); err != nil {
					return err
				}
			} else {
				if err := r.warn(
					"route %q: cannot resolve capability for route_type %q in section %q; skipping target",
					rt.Name, routeType, section); err != nil {
					return err
				}
				continue
			}

			name := getStr(modelMap, "name")
			// A description equal to the model name is the forward converter's
			// default; drop it so round trips stay clean.
			semanticDesc := getStr(target, "description")
			if semanticDesc == name {
				semanticDesc = ""
			}
			tm := aigw.TargetModel{
				Name:         name,
				Weight:       getInt(target, "weight"),
				SemanticDesc: semanticDesc,
				Config:       aigw.TargetModelConfig{Type: providerType},
			}
			d := defoldTarget(target, providerType)
			if providerType == aimap.KongInferenceProvider {
				if (aigw.ProviderConfig{Auth: d.auth}).HasAuth() || (d.allowOverride != nil && *d.allowOverride) {
					if err := r.warn(
						"route %q: Kong Inference uses managed authentication. Upstream auth is omitted",
						rt.Name,
					); err != nil {
						return err
					}
				}
				d.auth, d.allowOverride = aigw.ProviderAuth{}, nil
			}
			tm.AllowAuthOverride = d.allowOverride
			dropEndpointUpstreamURL(&d, section, spec)
			tm.Config.Options = d.options
			tm.Provider = r.providerFor(providerType, &d)

			// Mirrors convert's target dedup: key on the whole reconstructed
			// target, not just its name, so targets sharing a model name but
			// differing in synthesized provider (distinct auth/options) or
			// weight are all kept. One target reached through several
			// capabilities still fingerprints identically (capability lives on
			// the model, not the target), so those collapse as before.
			key := targetFingerprint(tm)

			// With neither model FK nor alias, groups key by route, so a
			// capability's primary and secondary routes — emitted by the forward
			// converter side by side with the same targets — would become two
			// models instead of one. Fold whichever is processed second into the
			// group the first one created; route order in the source document is
			// not guaranteed (only the forward converter emits primary first), so
			// this must not depend on which spec, primary or secondary, comes first.
			var g *modelGroup
			if groupFK == "" && alias == "" {
				g = acc.aliaslessGroupServing(capability, bases, key)
			}
			if g == nil {
				var err error
				g, err = r.modelGroupFor(acc, rt, spec, groupFK, alias, llmFormat, bases, cfg, nextEntry, refs, acls, idpRefs)
				if err != nil {
					return err
				}
			}
			g.recordTransport(rt)
			if seq := &acc.routeGroups[len(acc.routeGroups)-1]; !slices.Contains(*seq, g) {
				*seq = append(*seq, g)
			}
			if realtimeModel != "" {
				r.mergeAliasGroupMembers(g, realtimeModel)
			}
			if !slices.ContainsFunc(g.model.Formats, func(f aigw.Format) bool { return f.Type == llmFormat }) {
				g.model.Formats = append(g.model.Formats, aigw.Format{Type: llmFormat})
			}
			liftLogging(g, getMap(target, "logging"), providerType, spec)
			if !g.headerSet && (spec == nil || aimap.SupportsModelNameHeader(*spec)) {
				g.model.Config.Model.NameHeader = getBool(cfg, "model_name_header")
				g.headerSet = true
			}
			if hasTag(proxy.Tags, aimap.UnlistedModelTag) {
				g.model.Config.Listed = boolPtr(false)
			}
			if capability != "" {
				if len(ties) == 0 {
					g.capsUntied[capability] = true
				} else {
					g.capTies[capability] = append(g.capTies[capability], append([]string{capability}, ties...))
				}
				if !g.capsSeen[capability] {
					g.capsSeen[capability] = true
					g.caps = append(g.caps, capability)
				}
			}

			if !g.targetsSeen[key] {
				g.targetsSeen[key] = true
				g.model.TargetModels = append(g.model.TargetModels, tm)
			}
		}
	}
	return nil
}

// warnSharedRouteFKs warns for each model FK that several ai-proxy-advanced
// plugins of rt use. Two models with one alias on one route make such plugins.
// Revert merges them into one model.
func (r *Reverter) warnSharedRouteFKs(rt *kong.Route, proxies []*kong.Plugin) error {
	count := map[string]int{}
	for _, proxy := range proxies {
		if proxy.Model == nil {
			continue
		}
		fk := string(*proxy.Model)
		count[fk]++
		// The second plugin is the first duplicate. Each FK gets one warning.
		if count[fk] == 2 { //nolint:mnd
			if err := r.warn(
				"route %q: several ai-proxy-advanced plugins use ai-models entry %q; merging them into one model",
				rt.Name, fk); err != nil {
				return err
			}
		}
	}
	return nil
}

// liftLogging lifts the logging of one target into g. Logging is per target
// in ai-proxy-advanced but one block in the AI Gateway model. A value comes
// from the first target whose endpoint supports it. A spec of nil supports
// every value.
func liftLogging(g *modelGroup, block map[string]any, providerType string, spec *aimap.EndpointSpec) {
	if g.model.Config.Logging == nil {
		g.model.Config.Logging = loggingFromBlockWithDefaults(nil, false, false)
	}
	if v, ok := block["log_statistics"].(bool); ok {
		switch {
		case spec != nil && !aimap.LogStatisticsSupported(providerType, *spec):
			g.statsForced = true
		case !g.statsSet:
			g.model.Config.Logging.Statistics = &v
			g.statsSet = true
		}
	}
	if v, ok := block["log_payloads"].(bool); ok {
		switch {
		case spec != nil && aimap.IsWebSocketEndpoint(*spec):
			g.payloadsForced = true
		case !g.payloadsSet:
			g.model.Config.Logging.Payloads = &v
			g.payloadsSet = true
		}
	}
}

// finishLogging leaves a value unset when only forcing endpoints gave it.
// The forward default then gives the same output. A statistics value equal
// to the default also stays unset next to a forcing endpoint. Set
// explicitly, it would give a CONFIG_FIELD_OVERRIDDEN warning.
func (g *modelGroup) finishLogging() {
	l := g.model.Config.Logging
	if l == nil {
		return
	}
	if g.statsForced && (!g.statsSet || *l.Statistics == aimap.DefaultLogStatistics) {
		l.Statistics = nil
	}
	if !g.payloadsSet && g.payloadsForced {
		l.Payloads = nil
	}
}

// capabilities returns the capabilities of g in pair order. It leaves out a
// capability that only tied routes give when a route without a tie gives
// another capability of the same tie.
func (g *modelGroup) capabilities() []string {
	var out []string
	for _, capability := range g.caps {
		if !g.capsUntied[capability] && slices.ContainsFunc(g.capTies[capability], func(tie []string) bool {
			return slices.ContainsFunc(tie, func(other string) bool { return other != capability && g.capsUntied[other] })
		}) {
			continue
		}
		out = append(out, capability)
	}
	return aimap.OrderCapabilities(out)
}

// formats returns the formats of g in pair order.
func (g *modelGroup) formats() []aigw.Format {
	types := make([]string, len(g.model.Formats))
	for i, f := range g.model.Formats {
		types[i] = f.Type
	}
	out := make([]aigw.Format, 0, len(types))
	for _, t := range aimap.OrderFormats(types) {
		out = append(out, aigw.Format{Type: t})
	}
	return out
}

// modelRoutePaths returns the Config.Route.Paths of a model recovered from the
// given base paths: nil for the single default base path.
func modelRoutePaths(bases []string) []string {
	if len(bases) > 1 || (len(bases) == 1 && !isDefaultBasePath(bases[0])) {
		return bases
	}
	return nil
}

// aliaslessGroupServing returns the alias-less group that already serves
// capability at the given base paths through the target fingerprinted as
// targetKey, or nil when there is none.
func (acc *modelAcc) aliaslessGroupServing(capability string, bases []string, targetKey string) *modelGroup {
	paths := modelRoutePaths(bases)
	for _, key := range acc.order {
		g := acc.groups[key]
		if g.aliasless && g.capsSeen[capability] && g.targetsSeen[targetKey] &&
			slices.Equal(g.model.Config.Route.Paths, paths) {
			return g
		}
	}
	return nil
}

func hasTag(tags []string, want string) bool {
	for _, tag := range tags {
		if tag == want {
			return true
		}
	}
	return false
}

// modelGroupFor finds or creates the model group for a plugin's model FK (or,
// FK-less, for an alias or the route), seeding model-level config from the
// plugin config. A non-empty fkName names the group directly (the type "model"
// case where ai-proxy-advanced carries an ai-model FK).
//
// Models on different routes can share one ai-models entry. Each base path
// and route config of the entry then gets its own group.
func (r *Reverter) modelGroupFor(
	acc *modelAcc, rt *kong.Route, spec *aimap.EndpointSpec, fkName, alias, llmFormat string, bases []string,
	cfg map[string]any, nextEntry func() map[string]any, refs []string, acls aigw.ACLs, idpRefs []string,
) (*modelGroup, error) {
	var key string
	switch {
	case fkName != "":
		key = "model:" + fkName
	case alias != "":
		key = "alias:" + alias
	default:
		key = "route:" + rt.Name
	}
	lifted := liftModelRoute(rt, spec)
	paths := modelRoutePaths(bases)
	split, familyKey := false, ""
	if g, ok := acc.groups[key]; ok {
		base := key
		for _, k := range append([]string{base}, acc.splits[base]...) {
			g := acc.groups[k]
			if slices.Equal(g.model.Config.Route.Paths, paths) && sameModelRoute(g.model.Config.Route, lifted) &&
				g.methodsAgree(spec, rt) && maps.EqualFunc(g.proxyConfig, modelProxyConfig(cfg), reflect.DeepEqual) &&
				g.headerAgrees(spec, cfg) {
				fillModelRoute(&g.model.Config.Route, lifted)
				g.recordMethods(spec, rt)
				mergeAliasIntoGroup(g, alias, refs, acls, idpRefs)
				return g, nil
			}
		}
		if g.aliasless {
			mergeAliasIntoGroup(g, alias, refs, acls, idpRefs)
			return g, nil
		}
		familyKey = base
		// The key only has to be unique in acc.groups. The model name comes
		// from splitModelName.
		key = fmt.Sprintf("%s#%d", base, len(acc.splits[base]))
		acc.splits[base] = append(acc.splits[base], key)
		split = true
	}

	var name string
	aliasless := false
	switch {
	case fkName != "":
		name = fkName
		if alias != "" {
			if _, ok := r.aiModelByAlias[alias]; ok {
				r.aiModelUsed[alias] = true
			}
		}
	case alias != "":
		if n, ok := r.aiModelByAlias[alias]; ok {
			name = n
			r.aiModelUsed[alias] = true
		} else {
			name = deriveModelName(alias)
			if r.hasAIModels() {
				if err := r.warn("no ai-models entry for alias %q; deriving model name %q", alias, name); err != nil {
					return nil, err
				}
			}
		}
	default:
		// Provisional; finalizeModels matches alias-less groups to alias-less
		// ai-models entries by position when the counts line up.
		name = rt.Name
		aliasless = true
	}
	if split {
		name = r.splitModelName(acc, name)
	}

	g := &modelGroup{
		capsSeen:    map[string]bool{},
		targetsSeen: map[string]bool{},
		capsUntied:  map[string]bool{},
		capTies:     map[string][][]string{},
		aliasless:   aliasless,
		routeName:   rt.Name,
		firstRoute:  acc.routes,
		split:       split,
		familyKey:   familyKey,
		proxyConfig: modelProxyConfig(cfg),
		alias:       cmp.Or(alias, fkName),
		model: aigw.Model{
			Type:     "model",
			Name:     name,
			Formats:  []aigw.Format{{Type: llmFormat}},
			Policies: refs,
			Access:   aigw.ModelAccess{ACLs: acls, AuthStrategies: idpRefs},
		},
	}
	g.model.Config.Route.Paths = paths
	switch {
	case alias != "":
		setAliasField(&g.model.Config.Route.Model, alias, name, nextEntry())
	case split:
		g.model.Config.Route.Model.Values = []string{fkName}
	}
	applyLiftedRoute(&g.model.Config.Route, lifted)
	g.recordMethods(spec, rt)
	g.model.Config.ResponseStreaming = getStr(cfg, "response_streaming")
	g.model.Config.Proxy = proxyFromConfig(getMap(cfg, "proxy_config"))
	g.model.Config.MaxRequestBodySize = getInt(cfg, "max_request_body_size")
	balancer, change := balancerFromConfig(
		getMap(cfg, "balancer"), aimap.VectorDBFromPlugin(cfg["vectordb"]), cfg["embeddings"],
		sessionAffinityFromConfig(getMap(cfg, "conversation_state")),
	)
	g.model.Config.Balancer = balancer
	if err := r.warnTradeoffChange(name, change); err != nil {
		return nil, err
	}
	acc.groups[key] = g
	acc.order = append(acc.order, key)
	return g, nil
}

// modelProxyKeys are the ai-proxy-advanced config keys that come from one
// model config. Plugins with different values belong to different models.
var modelProxyKeys = []string{
	"max_request_body_size", "response_streaming", "proxy_config", "balancer", "vectordb", "embeddings",
	"conversation_state",
}

// headerAgrees reports whether a plugin with cfg can join g by its
// model_name_header. modelProxyKeys leaves out this key. Forward writes false
// on every endpoint without name header support.
func (g *modelGroup) headerAgrees(spec *aimap.EndpointSpec, cfg map[string]any) bool {
	if !g.headerSet || (spec != nil && !aimap.SupportsModelNameHeader(*spec)) {
		return true
	}
	return reflect.DeepEqual(g.model.Config.Model.NameHeader, getBool(cfg, "model_name_header"))
}

func modelProxyConfig(cfg map[string]any) map[string]any {
	out := map[string]any{}
	for _, k := range modelProxyKeys {
		if v, ok := cfg[k]; ok {
			out[k] = v
		}
	}
	return out
}

// splitModelName returns a model name for a split group of base. The name
// differs from every ai-models entry and every group.
func (r *Reverter) splitModelName(acc *modelAcc, base string) string {
	used := func(name string) bool {
		if _, ok := r.aiModelByName[name]; ok {
			return true
		}
		for _, g := range acc.groups {
			if g.model.Name == name {
				return true
			}
		}
		return false
	}
	for n := 2; ; n++ {
		if name := fmt.Sprintf("%s-%d", base, n); !used(name) {
			return name
		}
	}
}

// mergeAliasIntoGroup folds another alias of an already-built group's
// underlying model into its Route.Model.Values, seeding the list with the
// group's own (canonical) alias first if this is the first fold, and folds in
// refs/acls/idpRefs (this alias's own route+model-scoped guard plugins,
// computed by the caller from modelGuards) — those are never visited again
// once modelGroupFor's early-return path is taken, so without this they would
// be silently dropped for every alias but the canonical one.
func mergeAliasIntoGroup(g *modelGroup, alias string, refs []string, acls aigw.ACLs, idpRefs []string) {
	for _, ref := range refs {
		if !slices.Contains(g.model.Policies, ref) {
			g.model.Policies = append(g.model.Policies, ref)
		}
	}
	mergeACLs(&g.model.Access.ACLs, acls)
	for _, ref := range idpRefs {
		if !slices.Contains(g.model.Access.AuthStrategies, ref) {
			g.model.Access.AuthStrategies = append(g.model.Access.AuthStrategies, ref)
		}
	}

	if alias == "" || alias == g.model.Name {
		return
	}
	if slices.Contains(g.model.Config.Route.Model.Values, alias) {
		return
	}
	if len(g.model.Config.Route.Model.Values) == 0 {
		g.model.Config.Route.Model.Values = append(g.model.Config.Route.Model.Values, g.model.Name)
	}
	g.model.Config.Route.Model.Values = append(g.model.Config.Route.Model.Values, alias)
	g.mergedFKs = append(g.mergedFKs, alias)
}

// mergeACLs folds src into dst, appending allow, deny, allow_when, and
// deny_when entries in first-seen order with dedup. ACL rules carried by
// several of a model's aliases or by several model-scoped acl plugins union
// instead of overwriting each other.
func mergeACLs(dst *aigw.ACLs, src aigw.ACLs) {
	for _, name := range src.Allow {
		if !slices.Contains(dst.Allow, name) {
			dst.Allow = append(dst.Allow, name)
		}
	}
	for _, name := range src.Deny {
		if !slices.Contains(dst.Deny, name) {
			dst.Deny = append(dst.Deny, name)
		}
	}
	for _, name := range src.AllowWhen {
		if !slices.Contains(dst.AllowWhen, name) {
			dst.AllowWhen = append(dst.AllowWhen, name)
		}
	}
	for _, name := range src.DenyWhen {
		if !slices.Contains(dst.DenyWhen, name) {
			dst.DenyWhen = append(dst.DenyWhen, name)
		}
	}
}

// mergeableAliasFKs partitions a route's ai-proxy-advanced plugins into
// equivalence classes: plugins carrying the same convert-written
// aimap.EncodeModelAliasGroup marker (see aiModelAliasGroup) and otherwise
// identical config (modulo their own model FK and each target's model_alias)
// are different aliases of the one model a route.model.values fan-out
// produced (see convert.convertModels). The marker is required, not just a
// tie-breaker: without it, this shape is indistinguishable from N
// independently-authored models that happen to be config-identical
// and merging those would silently corrupt them into one.
//
// A class's canonical member is the one whose FK the marker names (the
// source model's first alias, which convert tags every copy with), falling
// back to the first-seen member when none matches. Plugin order is not
// trusted: a live Admin API dump makes no ordering promise.
//
// Returns proxies reordered so each class's canonical member is processed
// first, at the position of the class's first-seen member (the group it
// creates then seeds route.model.values with the canonical alias), and a map
// from every non-canonical member's FK to its canonical member's FK; members
// outside any multi-FK class are absent from the map.
func (r *Reverter) mergeableAliasFKs(proxies []*kong.Plugin) ([]*kong.Plugin, map[string]string) {
	type class struct {
		first     int // index of the first-seen member in proxies
		canonical int // index of the canonical member in proxies
	}
	classes := map[string]*class{}
	shapeOf := make([]string, len(proxies))
	for i, proxy := range proxies {
		if proxy.Model == nil {
			continue
		}
		fkName := string(*proxy.Model)
		group := r.aiModelAliasGroup(fkName)
		if group == "" {
			continue
		}
		shape := group + "\x00" + proxyShapeFingerprint(proxy.Config)
		shapeOf[i] = shape
		c, ok := classes[shape]
		if !ok {
			classes[shape] = &class{first: i, canonical: i}
			continue
		}
		if fkName == group && string(*proxies[c.canonical].Model) != group {
			c.canonical = i
		}
	}

	ordered := make([]*kong.Plugin, 0, len(proxies))
	redirect := map[string]string{}
	for i, proxy := range proxies {
		c, ok := classes[shapeOf[i]]
		if !ok {
			ordered = append(ordered, proxy)
			continue
		}
		canon := proxies[c.canonical]
		switch i {
		case c.first:
			ordered = append(ordered, canon)
			if c.canonical != i {
				ordered = append(ordered, proxy)
			}
		case c.canonical:
			// Already emitted at the class's first-seen position.
		default:
			ordered = append(ordered, proxy)
		}
		if i != c.canonical {
			redirect[string(*proxy.Model)] = string(*canon.Model)
		}
	}
	return ordered, redirect
}

// mergeAliasGroupMembers folds into g every other ai-models entry of the alias
// group that canonical names. A realtime-only model has no FK-scoped plugin
// copies, so the ai-models entries are the only record of its other aliases.
func (r *Reverter) mergeAliasGroupMembers(g *modelGroup, canonical string) {
	for _, m := range r.src.AIModels {
		if m.Name != canonical && r.aiModelAliasGroup(m.Name) == canonical {
			mergeAliasIntoGroup(g, m.Name, nil, aigw.ACLs{}, nil)
		}
	}
}

// aiModelAliasGroup returns the aimap.EncodeModelAliasGroup marker on name's
// ai_models entry, or "" if the entry doesn't exist or carries no marker.
func (r *Reverter) aiModelAliasGroup(name string) string {
	entry, ok := r.aiModelByName[name]
	if !ok {
		return ""
	}
	group, _ := aimap.DecodeModelAliasGroup(entry.Tags)
	return group
}

// proxyShapeFingerprint fingerprints an ai-proxy-advanced config with every
// target's model_alias stripped, so two plugins differing only in their own
// model FK and their target's alias fingerprint identically.
func proxyShapeFingerprint(cfg map[string]any) string {
	clone := make(map[string]any, len(cfg))
	for k, v := range cfg {
		clone[k] = v
	}
	if rawTargets, ok := clone["targets"].([]any); ok {
		targets := make([]any, len(rawTargets))
		for i, raw := range rawTargets {
			target, ok := raw.(map[string]any)
			if !ok {
				targets[i] = raw
				continue
			}
			tclone := make(map[string]any, len(target))
			for k, v := range target {
				tclone[k] = v
			}
			if model, ok := tclone["model"].(map[string]any); ok {
				mclone := make(map[string]any, len(model))
				for k, v := range model {
					if k != "model_alias" {
						mclone[k] = v
					}
				}
				tclone["model"] = mclone
			}
			targets[i] = tclone
		}
		clone["targets"] = targets
	}
	b, err := json.Marshal(clone)
	if err != nil {
		return fmt.Sprintf("%+v", clone)
	}
	return string(b)
}

// setAliasField reconstructs the Route.Model field an alias round-trips into.
// An alias without an explicit source keeps the format-specific selector
// implementation implicit. Explicit body/header overrides retain their field names.
func setAliasField(model *aigw.ModelSelectorConfig, alias, name string, entry map[string]any) {
	if entry != nil {
		switch getStr(entry, "source") {
		case "body":
			if bodyPath := getStr(entry, "body_path"); bodyPath != "" && bodyPath != "model" {
				model.Body = aigw.ModelBodySelectorConfig{BodyParam: bodyPath}
				model.Values = []string{alias}
				return
			}
		case "header":
			if headerName := getStr(entry, "header_name"); headerName != "" {
				model.Header = aigw.ModelHeaderSelectorConfig{HeaderParam: headerName}
				model.Values = []string{alias}
				return
			}
		case "path":
			// accumulateModelRoute rejects the legacy flat schema's
			// path_pattern shape outright (errIrreversiblePathPattern), so any
			// "path" entry reaching here still carries its pcre_capture_name.
			captureName := getStr(entry, "pcre_capture_name")
			if captureName != "" {
				model.Path = aigw.ModelPathSelectorConfig{PathParam: captureName}
			}
			if alias != name {
				model.Values = []string{alias}
			}
			return
		}
	}
	if alias != name {
		model.Values = []string{alias}
	}
}

// selectorSourceEntries returns the route's selector shapes, preferring the
// current config.sources array and falling back to the legacy flat form.
func selectorSourceEntries(selector *kong.Plugin) []map[string]any {
	if selector == nil {
		return nil
	}
	if sources := getSlice(selector.Config, "sources"); len(sources) > 0 {
		entries := make([]map[string]any, 0, len(sources))
		for _, raw := range sources {
			if entry, ok := raw.(map[string]any); ok {
				entries = append(entries, entry)
			}
		}
		return entries
	}
	if getStr(selector.Config, "source") != "" {
		return []map[string]any{selector.Config}
	}
	return nil
}

// finalizeModels applies model-scoped (ai-models FK) plugins, classifies the
// model type, emits the models in first-seen order, and reports orphans.
func (r *Reverter) finalizeModels(acc *modelAcc) error {
	if err := r.nameAliaslessGroups(acc); err != nil {
		return err
	}

	built := map[string]bool{}
	for _, key := range r.orderedModelKeys(acc) {
		g := acc.groups[key]
		g.model.Capabilities = g.capabilities()
		g.model.Formats = g.formats()
		g.finishLogging()
		g.finishProtocols()
		if isAPIOnly(g.model.Capabilities) {
			g.model.Type = "api"
		}
		if entry, ok := r.aiModelByName[g.model.Name]; ok {
			g.model.ID = entry.ID
			// The fan-out marker tag is converter bookkeeping, not a label.
			_, rest := aimap.DecodeModelAliasGroup(entry.Tags)
			g.model.Labels = r.tagsToLabels(rest)
		}

		// Guard plugins scoped to the model's own FK and to every merged
		// fan-out alias FK all belong to this model; register each policy once.
		seenPolicy := make(map[string]bool, len(g.model.Policies))
		for _, name := range g.model.Policies {
			seenPolicy[name] = true
		}
		for _, fk := range append([]string{g.model.Name}, g.mergedFKs...) {
			for _, p := range r.idx.model[fk] {
				if p.Name == "acl" {
					// Multiple model-scoped acl plugins (one per merged alias)
					// union their allow/deny lists; the last must not win.
					mergeACLs(&g.model.Access.ACLs, aclsFromBlock(p.Config))
					continue
				}
				policyName := r.registerPolicy(p, false).Name
				if seenPolicy[policyName] {
					continue
				}
				seenPolicy[policyName] = true
				g.model.Policies = append(g.model.Policies, policyName)
			}
			built[fk] = true
		}
		r.out.Models = append(r.out.Models, g.model)
	}

	// ai-models entries that no target references: emit a minimal model. An
	// entry is referenced when a target consumed its effective alias (its
	// explicit alias, or its name under the AI Gateway 2.0 convention where
	// the name carries the alias) — the built model may be named after the
	// source model (a plugin's model FK), not the alias, so match on usage.
	for _, m := range r.src.AIModels {
		if built[m.Name] || r.aiModelUsed[aiModelAlias(m)] {
			continue
		}
		if err := r.warn(
			"ai-models entry %q is not referenced by any ai-proxy-advanced target; emitting a minimal model",
			m.Name); err != nil {
			return err
		}
		model := aigw.Model{Type: "model", ID: m.ID, Name: m.Name}
		if m.Alias != "" {
			model.Config.Route.Model.Values = []string{m.Alias}
		}
		_, rest := aimap.DecodeModelAliasGroup(m.Tags)
		model.Labels = r.tagsToLabels(rest)
		built[m.Name] = true
		r.out.Models = append(r.out.Models, model)
	}

	// Model-scoped plugins referencing unknown models.
	var fkNames []string
	for name := range r.idx.model {
		if !built[name] {
			fkNames = append(fkNames, name)
		}
	}
	sort.Strings(fkNames)
	for _, name := range fkNames {
		if err := r.warn("plugins scoped to unknown model %q; dropped", name); err != nil {
			return err
		}
	}
	return nil
}

// orderedModelKeys restores the source ai-models order when it is available.
// Multiple models can now share one default selector route, so route traversal
// alone is not a stable representation of the model declaration order.
func (r *Reverter) orderedModelKeys(acc *modelAcc) []string {
	byName := make(map[string]string, len(acc.order))
	for _, key := range acc.order {
		byName[acc.groups[key].model.Name] = key
	}

	ordered := make([]string, 0, len(acc.order))
	seen := make(map[string]bool, len(acc.order))
	for _, model := range r.src.AIModels {
		if key, ok := byName[model.Name]; ok {
			ordered = append(ordered, key)
			seen[key] = true
			acc.groups[key].hasEntry = true
		}
	}
	for _, key := range acc.order {
		if !seen[key] && !acc.groups[key].split {
			ordered = append(ordered, key)
		}
	}
	for _, key := range acc.order {
		if acc.groups[key].split {
			ordered = append(ordered, key)
		}
	}
	if len(acc.splits) == 0 {
		return ordered
	}
	ordered = acc.sortByRoutes(ordered)
	acc.giveEntriesToFirst(ordered)
	return ordered
}

// family returns the group that holds the ai-models entry of g.
func (acc *modelAcc) family(g *modelGroup) *modelGroup {
	if g.split {
		return acc.groups[g.familyKey]
	}
	return g
}

// sortByRoutes sorts keys into the model order of the converter. It keeps the
// model order on each route, the route order, and the ai-models entry order.
// On a cycle, keys stays.
func (acc *modelAcc) sortByRoutes(keys []string) []string {
	pos := make(map[*modelGroup]int, len(keys))
	for i, key := range keys {
		pos[acc.groups[key]] = i
	}
	// rowOf holds the ai-models position of each family.
	rowOf := map[*modelGroup]int{}
	for _, key := range keys {
		if g := acc.groups[key]; !g.split && g.hasEntry {
			rowOf[g] = len(rowOf)
		}
	}
	row := func(i int) int {
		if r, ok := rowOf[acc.family(acc.groups[keys[i]])]; ok {
			return r
		}
		return -1
	}

	after := make([][]int, len(keys))
	indegree := make([]int, len(keys))
	edge := func(a, b *modelGroup) {
		i, okA := pos[a]
		j, okB := pos[b]
		if !okA || !okB || i == j || slices.Contains(after[i], j) {
			return
		}
		after[i] = append(after[i], j)
		indegree[j]++
	}
	var prevFirst *modelGroup
	for _, seq := range acc.routeGroups {
		for i := 1; i < len(seq); i++ {
			edge(seq[i-1], seq[i])
		}
		if len(seq) > 0 {
			edge(prevFirst, seq[0])
			prevFirst = seq[0]
		}
	}

	byRoute := make([]int, 0, len(keys))
	for _, key := range acc.order {
		if i, ok := pos[acc.groups[key]]; ok {
			byRoute = append(byRoute, i)
		}
	}
	out := make([]string, 0, len(keys))
	done := make([]bool, len(keys))
	nextRow := 0
	for len(out) < len(keys) {
		next := -1
		for _, i := range byRoute {
			if !done[i] && indegree[i] == 0 && row(i) <= nextRow {
				next = i
				break
			}
		}
		if next < 0 {
			return keys
		}
		if row(next) == nextRow {
			nextRow++
		}
		done[next] = true
		out = append(out, keys[next])
		for _, j := range after[next] {
			indegree[j]--
		}
	}
	return out
}

// giveEntriesToFirst gives the name of each ai-models entry to the first
// model of its family in keys. The converter writes the entry from that
// model. That model therefore gets the ID and the labels.
func (acc *modelAcc) giveEntriesToFirst(keys []string) {
	seen := map[*modelGroup]bool{}
	for _, key := range keys {
		g := acc.groups[key]
		owner := acc.family(g)
		if owner == nil || seen[owner] {
			continue
		}
		seen[owner] = true
		if g == owner || len(owner.model.Config.Route.Model.Values) > 1 || len(owner.mergedFKs) > 0 {
			continue
		}
		g.model.Name, owner.model.Name = owner.model.Name, g.model.Name
		g.syncAliasValue()
		owner.syncAliasValue()
	}
}

// syncAliasValue sets route.model.values to the alias of g when the alias
// differs from the model name.
func (g *modelGroup) syncAliasValue() {
	sel := &g.model.Config.Route.Model
	if sel.Body != (aigw.ModelBodySelectorConfig{}) || sel.Header != (aigw.ModelHeaderSelectorConfig{}) {
		return
	}
	if g.model.Name == g.alias {
		sel.Values = nil
	} else {
		sel.Values = []string{g.alias}
	}
}

// nameAliaslessGroups assigns names to model groups whose targets carry no
// model_alias. When the alias-less groups line up one-to-one with ai-models
// entries that provide only naming help (either no alias, or the converter's
// historical alias==name default), they are matched by position; otherwise the
// route name stands in.
func (r *Reverter) nameAliaslessGroups(acc *modelAcc) error {
	var unnamed []*modelGroup
	for _, key := range acc.order {
		if g := acc.groups[key]; g.aliasless {
			unnamed = append(unnamed, g)
		}
	}
	if len(unnamed) == 0 {
		return nil
	}

	free := r.freeAIModels(acc)
	if len(free) != len(unnamed) {
		// One type api model with more than one capability or format makes
		// several alias-less routes with the same targets and base paths.
		if merged := mergeAliaslessGroups(acc, unnamed, false); len(merged) == len(free) {
			unnamed = mergeAliaslessGroups(acc, unnamed, true)
		}
	}
	if len(free) == len(unnamed) {
		for i, g := range unnamed {
			g.model.Name = free[i]
		}
		return nil
	}
	if !r.hasAIModels() {
		return nil
	}
	for _, g := range unnamed {
		if err := r.warn("route %q: targets carry no model_alias; using route name as model name", g.routeName); err != nil {
			return err
		}
	}
	return nil
}

// freeAIModels returns the names of the ai-models entries that only give
// naming help: the entry has no alias of its own, and no group with a model
// FK or alias uses it.
func (r *Reverter) freeAIModels(acc *modelAcc) []string {
	used := map[string]bool{}
	for _, key := range acc.order {
		if g := acc.groups[key]; !g.aliasless {
			used[g.model.Name] = true
			for _, fk := range g.mergedFKs {
				used[fk] = true
			}
		}
	}
	var free []string
	for _, m := range r.src.AIModels {
		if (m.Alias == "" || m.Alias == m.Name) && !used[m.Name] && !r.aiModelUsed[aiModelAlias(m)] {
			free = append(free, m.Name)
		}
	}
	return free
}

// mergeAliaslessGroups returns the alias-less groups after it merges the
// groups with equal targets and base paths, in first-seen order. It changes
// acc only when apply is true.
func mergeAliaslessGroups(acc *modelAcc, unnamed []*modelGroup, apply bool) []*modelGroup {
	byKey := map[string]*modelGroup{}
	var out []*modelGroup
	for _, g := range unnamed {
		targets := slices.Sorted(maps.Keys(g.targetsSeen))
		key := strings.Join(targets, "\x00") + "\x01" + strings.Join(g.model.Config.Route.Paths, "\x00")
		first, ok := byKey[key]
		if !ok {
			byKey[key] = g
			out = append(out, g)
			continue
		}
		if apply {
			first.absorb(g)
			acc.remove(g)
		}
	}
	return out
}

// absorb folds o into g. Both groups have the same targets and base paths.
func (g *modelGroup) absorb(o *modelGroup) {
	for _, capability := range o.caps {
		if !g.capsSeen[capability] {
			g.capsSeen[capability] = true
			g.caps = append(g.caps, capability)
		}
		if o.capsUntied[capability] {
			g.capsUntied[capability] = true
		}
		g.capTies[capability] = append(g.capTies[capability], o.capTies[capability]...)
	}
	for _, f := range o.model.Formats {
		if !slices.Contains(g.model.Formats, f) {
			g.model.Formats = append(g.model.Formats, f)
		}
	}
	mergeAliasIntoGroup(g, "", o.model.Policies, o.model.Access.ACLs, o.model.Access.AuthStrategies)
	if !g.statsSet && o.statsSet {
		g.model.Config.Logging.Statistics, g.statsSet = o.model.Config.Logging.Statistics, true
	}
	if !g.payloadsSet && o.payloadsSet {
		g.model.Config.Logging.Payloads, g.payloadsSet = o.model.Config.Logging.Payloads, true
	}
	if !g.headerSet && o.headerSet {
		g.model.Config.Model.NameHeader, g.headerSet = o.model.Config.Model.NameHeader, true
	}
	g.statsForced = g.statsForced || o.statsForced
	g.payloadsForced = g.payloadsForced || o.payloadsForced
}

// remove deletes g from acc.
func (acc *modelAcc) remove(g *modelGroup) {
	acc.order = slices.DeleteFunc(acc.order, func(key string) bool {
		if acc.groups[key] == g {
			delete(acc.groups, key)
			return true
		}
		return false
	})
}

// aiModelAlias returns the alias a target's model_alias references for an
// ai-models entry: its explicit alias when set, otherwise the entry name.
// AI Gateway 2.0 stores the alias as the ai-models name and leaves alias
// unset (see convert.convertModels), so the name is the effective alias
// there; older/hand-written configs set alias explicitly.
func aiModelAlias(m kong.AIModel) string {
	if m.Alias != "" {
		return m.Alias
	}
	return m.Name
}

// hasAIModels reports whether the source document declares any ai-models
// entries. Older gateways predate the entity, so absence is normal and the
// naming fallbacks run without warning.
func (r *Reverter) hasAIModels() bool { return len(r.src.AIModels) > 0 }

// isAPIOnly reports whether the capabilities indicate an "api" model
// (files/batches/skills lifecycle APIs rather than synchronous generation).
func isAPIOnly(caps []string) bool {
	if len(caps) == 0 {
		return false
	}
	for _, c := range caps {
		if !aimap.IsAPICapability(c) {
			return false
		}
	}
	return true
}

// sessionAffinityFromConfig reverses convert.modelConversationState.
// shortcut: redis state has no Datastore entity to point at, so it is dropped.
// Upgrade when revert emits datastores for plugin redis blocks.
func sessionAffinityFromConfig(cfg map[string]any) any {
	if cfg == nil {
		return nil
	}
	storage := map[string]any{"type": "local"}
	// The plugin config holds the resolved connection, not the datastore
	// reference, so the inline connection is the only form to restore.
	if getStr(cfg, "strategy") == "redis" {
		storage = map[string]any{"type": "redis"}
		if redis, ok := cfg["redis"].(map[string]any); ok {
			restoreRedisBlocks(storage, redis)
		}
	}
	out := map[string]any{"storage": storage}
	for _, key := range []string{"enabled", "ttl"} {
		if v, ok := cfg[key]; ok {
			out[key] = v
		}
	}
	return out
}

// restoreRedisBlocks changes the flat plugin keys of a redis connection back to
// the nested API blocks. Keys without a block stay where they are.
func restoreRedisBlocks(storage, redis map[string]any) {
	for k, v := range redis {
		if k == "cloud_authentication" {
			storage[k] = restoreCloudAuth(v)
			continue
		}
		block, field, ok := cutRedisBlockPrefix(k)
		if !ok {
			storage[k] = v
			continue
		}
		nested, _ := storage[block].(map[string]any)
		if nested == nil {
			nested = map[string]any{}
			storage[block] = nested
		}
		nested[field] = v
	}
}

// cutRedisBlockPrefix splits a flat plugin key into its block and field names.
func cutRedisBlockPrefix(key string) (string, string, bool) {
	for _, block := range []string{"cluster", "keepalive", "sentinel"} {
		if field, ok := strings.CutPrefix(key, block+"_"); ok {
			return block, field, true
		}
	}
	return "", "", false
}

// restoreCloudAuth changes the flat cloud auth back to the API variant form.
// The auth_provider value becomes the type discriminator.
func restoreCloudAuth(v any) any {
	auth, ok := v.(map[string]any)
	if !ok {
		return v
	}
	provider := getStr(auth, "auth_provider")
	if provider == "" {
		return auth
	}
	out := map[string]any{"type": provider}
	for k, val := range auth {
		if k == "auth_provider" {
			continue
		}
		out[strings.TrimPrefix(k, provider+"_")] = val
	}
	return out
}

// tradeoffChange is a data plane number that revert cannot keep as it is.
// A dropped number has no API value. Otherwise it reverts as the nearest custom
// number, to.
type tradeoffChange struct {
	field   string
	from    any
	to      float64
	dropped bool
}

// warnTradeoffChange warns about a data plane number that revert changes or
// drops.
func (r *Reverter) warnTradeoffChange(model string, change *tradeoffChange) error {
	switch {
	case change == nil:
		return nil
	case change.dropped:
		return r.warn("model %q: no API cost_quality_tradeoff gives the intelligent balancer %s %v, so "+
			"revert drops it, and the balancer may behave differently", model, change.field, change.from)
	default:
		return r.warn("model %q: the intelligent balancer %s %v is not a whole custom number, so it "+
			"reverts as the nearest, cost_quality_tradeoff value %v, and the balancer may behave differently",
			model, change.field, change.from, change.to)
	}
}

// balancerFromConfig reverses convert.balancerConfig, dropping the implicit
// {algorithm: round-robin} default the forward converter emits. The hoisted
// config keys are folded back into the balancer block, mirroring convert. It
// also returns the data plane number that revert changes or drops, if any.
func balancerFromConfig(
	cfg map[string]any, vectordb, embeddings, sessionAffinity any,
) (*aigw.Balancer, *tradeoffChange) {
	algo := getStr(cfg, "algorithm")
	fields := map[string]any{}
	for k, v := range cfg {
		if k != "algorithm" {
			fields[k] = v
		}
	}
	var change *tradeoffChange
	if algo == aimap.IntelligentAlgorithm {
		change = intelligentFromConfig(fields)
		if classifier, ok := fields["classifier"].(map[string]any); ok {
			fields["classifier"] = aimap.ClassifierFromPlugin(classifier)
		}
	}
	if vectordb != nil {
		fields["vectordb"] = vectordb
	}
	if embeddings != nil {
		fields["embeddings"] = embeddings
	}
	if sessionAffinity != nil {
		fields["session_affinity"] = sessionAffinity
	}
	if len(cfg) == 0 && len(fields) == 0 {
		return nil, change
	}
	if algo == "round-robin" && len(fields) == 0 {
		return nil, change
	}
	return &aigw.Balancer{Algorithm: algo, Fields: fields}, change
}

// intelligentFromConfig changes the intelligent balancer tradeoff fields of
// the ai-proxy-advanced form back to the API cost_quality_tradeoff object.
// The API has no margin field. A preset or a custom number sets it. Without a
// strategy the balancer is weighted.
func intelligentFromConfig(fields map[string]any) *tradeoffChange {
	margin, hasMargin := fields["margin"]
	delete(fields, "margin")
	number, hasNumber := fields["cost_quality_tradeoff"]
	delete(fields, "cost_quality_tradeoff")
	preset, isPreset := aimap.PresetFromPlugin(number)
	var custom float64
	var exact, hasCustom bool
	var field string
	var from any
	switch fields["strategy"] {
	case aimap.MarginStrategy:
		if hasMargin {
			custom, exact, hasCustom = aimap.CustomFromMargin(preset, margin)
			field, from = "margin", margin
		}
	case nil, aimap.WeightedStrategy:
		if hasNumber && !isPreset {
			custom, exact, hasCustom = aimap.CustomFromPlugin(number)
			field, from = "cost_quality_tradeoff", number
		}
	}
	switch {
	case hasCustom:
		tradeoff := aimap.CostQualityTradeoff{Type: aimap.CustomCostQualityTradeoff, Value: custom}
		fields["cost_quality_tradeoff"] = tradeoff.ToAPI()
	case isPreset:
		fields["cost_quality_tradeoff"] = aimap.CostQualityTradeoff{Type: preset}.ToAPI()
		return nil
	case hasNumber:
		return &tradeoffChange{field: "cost_quality_tradeoff", from: number, dropped: true}
	default:
		return nil
	}
	if exact {
		return nil
	}
	return &tradeoffChange{field: field, from: from, to: custom}
}

// deriveModelName derives a model name from an alias when no ai-models entry
// maps it: the "@scope/" prefix is stripped and non-name characters dashed
// (e.g. "@openai/gpt-5.2" -> "gpt-5-2").
func deriveModelName(alias string) string {
	s := strings.TrimPrefix(alias, "@")
	if _, after, ok := strings.Cut(s, "/"); ok && strings.HasPrefix(alias, "@") {
		s = after
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	return b.String()
}

// allTargetsPassthrough reports whether every target of an ai-proxy-advanced plugin carries the
// passthrough route_type, which is the only shape the plugin accepts: it refuses to mix
// passthrough targets with any other route_type.
func allTargetsPassthrough(cfg map[string]any) bool {
	targets := getSlice(cfg, "targets")
	if len(targets) == 0 {
		return false
	}
	for _, raw := range targets {
		target, ok := raw.(map[string]any)
		if !ok || getStr(target, "route_type") != aimap.PassthroughRouteType {
			return false
		}
	}
	return true
}

// dropEndpointUpstreamURL removes the upstream_url the forward converter
// generated for a Gemini interactions route of this target. One target
// serves several interactions routes, so the value may match another
// route's URL. A per-route check splits one target in two on revert.
// A URL on a non-default host gives back the upstream_base_url.
func dropEndpointUpstreamURL(d *defoldedTarget, section string, spec *aimap.EndpointSpec) {
	if spec == nil {
		return
	}
	stored, ok := d.options["upstream_url"].(string)
	if !ok {
		return
	}
	// A stored nil is the Kong schema default (Kong fills every options key
	// it knows with null), not a base URL the author set; presence alone
	// must not stop the URL drop, or a target served by several gemini
	// interactions routes keeps its per-route upstream_url and splits in
	// two on revert.
	if base, set := d.options[aimap.UpstreamBaseURLOption]; set && base != nil && base != "" {
		return
	}
	for _, ce := range aimap.SectionEndpoints(section) {
		base, ok := aimap.EndpointUpstreamBaseURL(section, ce.Spec, d.options, stored)
		if !ok {
			continue
		}
		delete(d.options, "upstream_url")
		if base != "" {
			d.options[aimap.UpstreamBaseURLOption] = base
		}
		if len(d.options) == 0 {
			d.options = nil
		}
		return
	}
}

// routeBase returns the base path that p has on rt. A prefixed mantle path of
// one base is also the standard path of a longer base. The base with the most
// mantle paths on rt wins. suffixes are ordered longest first, so the longest
// suffix wins a tie.
func routeBase(rt *kong.Route, p string, suffixes []aimap.EndpointSpec, spec aimap.EndpointSpec,
	format string,
) (string, bool) {
	var best string
	var bestCount int
	for _, s := range suffixes {
		b, ok := basePathFor(p, s)
		if !ok {
			continue
		}
		if n := mantlePathCount(rt, b, spec, format); n > bestCount {
			best, bestCount = b, n
		}
	}
	return best, bestCount > 0
}

// mantlePathCount counts the mantle paths of base that rt has.
func mantlePathCount(rt *kong.Route, base string, spec aimap.EndpointSpec, format string) int {
	count := 0
	for _, p := range aimap.MantleRoutePaths([]string{base}, spec, format, true) {
		if slices.Contains(rt.Paths, p) {
			count++
		}
	}
	return count
}

// hasMantleTarget reports whether proxy has a bedrock target with the mantle
// endpoint type.
func hasMantleTarget(proxy *kong.Plugin) bool {
	for _, raw := range getSlice(proxy.Config, "targets") {
		target, _ := raw.(map[string]any)
		options := getMap(getMap(getMap(target, "model"), "options"), "bedrock")
		if getStr(options, "endpoint_type") == aimap.BedrockEndpointTypeMantle {
			return true
		}
	}
	return false
}
