# ai-deck-converter

Translates between an **AI Gateway entity-model** YAML configuration and a
**Kong Gateway decK** declarative configuration (`_format_version: "3.0"`), in
either direction.

The AI Gateway model is a higher-level abstraction; its entities are realized in
Kong via Gateway entities plus the AI plugins (`ai-proxy-advanced`,
`ai-mcp-proxy`, `ai-a2a-proxy`). This tool performs that lowering so you can
author at the AI-Gateway level and deploy with decK — and the reverse lifting,
so an existing decK config (including hand-written ones) can be recovered into
the AI Gateway entity model.

## Install / build

```sh
make build
```

## Usage

```sh
# AI Gateway -> Kong decK (direction auto-detected from the input)
./ai-deck-converter -min-runtime-version 2.1 input.yaml

# Kong decK -> AI Gateway (auto-detected: decK docs carry _format_version)
./ai-deck-converter kong.yaml

# write to a file
./ai-deck-converter -min-runtime-version 2.1 -o kong.yaml input.yaml

# read from stdin
cat input.yaml | ./ai-deck-converter -min-runtime-version 2.1 -

# force a direction
./ai-deck-converter -direction from-deck kong.yaml

# emit Koko-style db-less output
./ai-deck-converter -direction to-dbless -min-runtime-version 2.1 input.yaml
```

### Flags

| Flag | Default | Description |
|---|---|---|
| `-o` | stdout | Output file path. |
| `-min-runtime-version` | none | Oldest AI Gateway release (`MAJOR.MINOR`, e.g. `2.1`) that must run the output. Required for `to-deck` and `to-dbless`; not valid with `from-deck`. Same value as the Konnect `min_runtime_version` field. See [Minimum runtime version](#minimum-runtime-version). |
| `-direction` | `auto` | Conversion direction: `auto`, `to-deck` (AI Gateway → decK), `to-dbless` (AI Gateway → db-less), or `from-deck` (decK → AI Gateway). Auto-detection keys off `_format_version`, which only decK documents carry. |
| `-strict` | `false` | Exit non-zero on warnings too. For `to-deck`/`to-dbless`, any issue fails the run. For `from-deck`, unresolved references and unconvertible entities become errors. |
| `-label-tag-prefix` | `""` | Prefix for label-derived tags, e.g. `aigw/` (prepended when converting to decK, stripped when reverting). |
| `-plugin-instance-names` | `false` | Give each generated plugin a deterministic `instance_name`, e.g. `ai-proxy-advanced.openai-gpt-4o-mini.openai-chat`, so Kong Manager and the Admin API can tell plugins of the same type apart. The name comes from the plugin type, its `ai_models` entry, and the name of its route, service, consumer, or consumer group. A route name can carry an order-based counter (e.g. `openai-chat-2`) when models split across routes, so adding a model can change the names on later routes. When two plugins get the same name, the later one gets no `instance_name` and a `CONFIG_FIELD_DROPPED` warning. Off by default because it changes the output. Not valid with `from-deck`; revert ignores `instance_name`. |

Conversion issues are printed to stderr, one per line, as
`SEVERITY CODE kind "name" [fields]: reason`. The converted config always goes
to stdout/`-o`. The exit code is 1 when an issue has the `ERROR` severity, or on
any issue with `-strict`. The reverse direction prints `warning:` lines.

## Minimum runtime version

Every forward conversion needs the oldest AI Gateway release that must run the
output, as `MAJOR.MINOR`. It is the `min_runtime_version` of the Konnect AI
Gateway. The converter supports `2.0` to `2.4`.

- An empty value, a value that is not `MAJOR.MINOR` (for example `2.1.0` or
  `latest`), or a value below `2.0` fails the run.
- A value above `2.4` gives a `WARNING` and converts for `2.4`.
- A feature that needs a newer release gives an
  `UNSUPPORTED_IN_MIN_RUNTIME_VERSION` issue. The rules in
  `internal/aimap/versions.go` decide whether the field is dropped with a
  `WARNING` or the entity is left out with an `ERROR`. See
  `docs/decisions/00225-dataplane-conversion-compatability.md`.

## Conversion issues

`convert.Convert` returns a `ConversionResult`: the Kong document, its
metadata, and every issue found during the run. It returns an `error` only when
the whole run fails, for example on invalid YAML. The caller decides which
issues stop its workflow. See
[RFC 00207](docs/decisions/00207-conversion-issue-reporting.md) for the design.

Each `ConversionIssue` has a `Code`, a `Severity`, a `Source`, and a `Reason`:

- **Severity** is `WARNING` (the converter worked around the issue) or `ERROR`
  (the output is invalid or diverges from the user intent).
- **Code** is one of `MISSING_REQUIRED_CONFIG_FIELD`, `UNDEFINED_REFERENCE`,
  `CONFIG_FIELD_OVERRIDDEN`, `CONFIG_FIELD_DROPPED`, `CONFIG_FIELD_IGNORED`,
  `CONFIG_FIELD_INVALID`, `BEHAVIOR_MAY_DIFFER`, or `INTERNAL_ERROR`. One code can
  occur with either severity. Handle an unknown code by its severity.
- **Source** names the entity: `Kind` is the singular form of its top-level
  document key (`model`, `mcp_server`, `agent`, `policy`, `custom_policy`,
  `auth_strategy`, `consumer`, `consumer_group`, `sni`, ...). `Fields` are
  paths relative to the entity, such as `targets[0].provider`.
- **Reason** is a human-readable message. It is not API, so do not parse it.

The converter continues after every issue. These rules decide what it emits:

- An entity that cannot be converted is left out with an `ERROR`. The other
  entities still convert. A panic in one entity gives `INTERNAL_ERROR`.
- A nested item that cannot be converted, such as an MCP tool without a
  `description` or a model target with an unknown provider, is left out with a
  `WARNING`. A model whose targets are all left out is itself left out with an
  `ERROR`.
- An entity that references an unknown or unconvertible auth strategy is left
  out, so it is never generated unprotected.
- A global or referenced policy that cannot be converted is left out with an
  `ERROR`. The entities that reference it still convert.
- When two models conflict, for example two passthrough models on one path,
  the later model in the document is left out.

## Library

```go
import (
    "github.com/Kong/ai-deck-converter/convert"
    "github.com/Kong/ai-deck-converter/revert"
)

// AI Gateway -> Kong decK
result, err := convert.Convert(srcYAML, convert.Options{MinRuntimeVersion: "2.1"})
for _, issue := range result.Issues {
    if issue.Severity == convert.Error { /* stop, or report */ }
}
deckYAML, err := result.Output.ToYAML()     // or result.Output.ToDBLess().ToYAML()
metadata := result.Metadata                 // or result.Output.ToDBLess().Metadata()

// Kong decK -> AI Gateway
aigwYAML, warnings, err := revert.Revert(deckYAML, revert.Options{})
```

`revert.RevertDocument` is also available if you already hold a parsed
`kong.Document`.

## Input format

A single YAML document grouping AI Gateway entities by kind. Credentials are
nested under their consumer.

```yaml
models:          [ ... ] # -> routes (per capability/format) + ai-proxy-advanced + ai-models
model_providers: [ ... ] # folded into ai-proxy-advanced targets (not standalone)
mcp_servers:     [ ... ] # -> Service + Route + ai-mcp-proxy
agents:          [ ... ] # -> Service + Route (+ ai-a2a-proxy for type: a2a, or for type: http with upstream auth)
policies:        [ ... ] # -> Kong plugins (global, or scoped per reference)
auth_strategies: [ ... ] # -> key-auth / openid-connect plugins on guarded routes
consumers:       [ ... ] # -> consumers (+ nested keyauth_credentials, groups)
consumer_groups: [ ... ] # -> consumer_groups
vaults:          [ ... ] # -> vaults
ca_certificates: [ ... ] # -> ca_certificates
```

A Model's `config.route.paths[0]` provides the **base path** (e.g. `/ai`); the
full route paths are derived per capability/format from the endpoint table.

`identity_providers` is the former name of `auth_strategies`, as the top-level
key and as the `access` reference list on models, agents, and MCP servers. The
converter rejects it with an error. Use `auth_strategies`.

See `convert/testdata/*/input.yaml` for worked examples.

## Entity mapping

| AI Gateway source | Kong decK output |
|---|---|
| Model | One **route per (provider endpoint, capability)** under a single shared `ai-gateway` Service, with the path derived from each of the model's `formats` (llm_format) + capability via the endpoint table. Routes follow the pair order: `openai` first, then the other formats sorted, and `generate` first in each format. A route carries only the targets that the data plane accepts on it (`aimap.TargetSupports`). Each route gets an `ai-proxy-advanced` plugin (`route:` FK) — models that resolve to the same endpoint share one route, contributing one `targets[]` entry each. Body-model routes also get an `ai-model-selector` plugin. One `ai-models` entry (`name` + `alias`) is emitted per model — one per `config.route.model.values` entry when the model declares several aliases, each with its own `ai-proxy-advanced` (and policy/ACL) copy scoped to that alias, so requests naming any alias select the model. |
| Route | Not a standalone Kong entity. A top-level `routes` entry names a route config (`name`, `enabled`, `config` with the route matchers). A Model, MCP Server, or Agent refers to it with `config.route.ref`, and cannot set other route fields next to `ref` (a Model can set `config.route.model`). The converter copies the Route `config` into each entity, so the Kong routes keep the matchers. A model Kong route is named `<route name>-<section>-<route label>`. An MCP server or agent Kong route is named `<route name>`. Each Kong route carries the tag `ai-gateway-route:<route name>`, which revert reads to rebuild the Route. Models can share a Route. They need equal `access.auth_strategies`, and a `passthrough` model needs a Route of its own. MCP servers and agents need a Route each, and a Route serves one kind of entity. An MCP server needs a Route with `hosts`, `paths`, `methods`, or `headers`. A broken rule or an unknown `ref` leaves out the entity with an error. A disabled Route and its entities make no output and no issue. A Route that no entity refers to makes no output. Revert cannot rebuild a disabled or unused Route, or the `display_name` and `labels` of a Route. |
| Provider | Not a standalone entity. Its `type` and `config.auth` populate each referencing target's `model.provider`, `model.options`, and `auth`. |
| MCP Server | Service + Route + `ai-mcp-proxy` (`config.mode` = source type). `access.acls` adds a Kong `acl` plugin on the route (listener / conversion-listener / passthrough-listener only). It permits exactly one of `allow`, `deny`, `allow_when`, or `deny_when`, and `allow_when`/`deny_when` require `min_runtime_version` 2.3. The acl plugin matches consumers, consumer groups, and authenticated groups, not `acl_attribute_type`. A `BEHAVIOR_MAY_DIFFER` warning flags `access.acls` on a route where no plugin identifies the caller, and `allow`/`deny` lists on an `oauth_access_token` server, where claim values match no caller. `access.default_tool_acls` and per-tool `access.acls` are written into the plugin config (`default_acl`, `tools[].acl`). `access.auth_strategies` + `access.metadata` (openid-connect) add an auth plugin and append `metadata.endpoint` to the route (listener / conversion-listener / passthrough-listener only); a `key-auth` strategy adds a `key-auth` plugin (and is rejected if `metadata` is set). The openid-connect strategy lowers to the `openid-connect` plugin itself. The strategy config is carried verbatim (`principals` included), the metadata becomes the plugin's `protected_resource_metadata` block, and `auth_methods` is forced to `[bearer]` (MCP routes validate bearer tokens only). The block requires `min_runtime_version` 2.3; below it the MCP server is left out with an `UNSUPPORTED_IN_MIN_RUNTIME_VERSION` error. Only metadata without a strategy lowers to the `ai-mcp-oauth2` plugin. `config.upstream.auth` (AWS SigV4) and the top-level `token_vault` lower to the plugin's `auth` record (mutually exclusive). A `conversion-only` server serves no MCP traffic of its own and cannot declare `access` itself, so its route gets a `pre-function` gate (tagged `aigw-generated:mcp-toolset-gate`) that answers 404 to any request not arriving over the unix socket `ai-mcp-proxy` re-enters Kong through to execute a listener's tool call: its tools are reachable only through the listeners that name it in `config.sources`, on their access terms. The gate is dropped again on revert. A `conversion-only` server that no listener names is dropped entirely, with a warning: it reaches no client. `key-auth` access on an MCP server keeps the strategy's `hide_credentials`, so a strategy that hides the key stops it at the gateway. An MCP server with `token_vault` is an exception: its `key-auth` plugin always gets `hide_credentials: false` (a `CONFIG_FIELD_OVERRIDDEN` warning when the strategy set `true`). Below `min_runtime_version` 2.4, a `conversion-listener` server is also an exception. Before AI Gateway 2.2, `ai-mcp-proxy` sends each tool call back through the server's own route, where key-auth needs the client's key. So its `key-auth` plugin gets `hide_credentials: false` and the server gets `config.server.forward_client_headers: true`, each with a `CONFIG_FIELD_OVERRIDDEN` warning when the configured value differs. From 2.2 a tool call is single-pass. The gate is 2.4 to keep the output of existing gateways. From `min_runtime_version` 2.4, both values stay as configured. An MCP server with `token_vault` needs the caller's bearer token (the Token Vault auth provider exchanges it for the upstream credential): the `openid-connect` plugin gets `hide_credentials: false` (warned when the strategy set `true`), and a metadata-only `ai-mcp-oauth2` plugin gets `passthrough_credentials: true` (the plugin clears the header by default). |
| Agent (`a2a`) | Service (`config.url`) + Route + `ai-a2a-proxy` plugin (logging). `config.upstream.auth` (AWS SigV4) lowers to the plugin's `auth` record, and `config.proxy` to `proxy_config`. |
| Agent (`http`) | Service (`config.url`) + Route, no AI plugin. With `config.upstream.auth` (AWS SigV4) and runtime 2.1 or later, the Route also gets an `ai-a2a-proxy` plugin with only the `auth` record, tagged `aigw:http-agent-upstream-auth`. Below 2.1, the converter drops the auth and reports a warning. |
| `budget_status: {exposed: true}` | Service `budget-status` (placeholder url `http://budget-status.upstream.local`) with one Route per auth set. Each Route has the path `~/v1/account/budgets/?$` and the `ai-budget-status` plugin. The plugin answers on a Konnect data plane and calls no upstream. An `openid-connect` strategy that reads a header other than `Authorization` gets a Route `budget-status-<header>` that matches that header alone (`<header>: ["~*.+"]`). Every other strategy, `key-auth` included, shares the Route `budget-status`, which has no header rule. A strategy whose `auth_methods` hold none of `bearer`, `introspection`, `userinfo` and `kong_oauth2` reads no bearer token, so it shares that route too. A header name is trimmed and lowercased, the part after `:` is dropped, and `authorization` is the default. An empty header value matches no header Route, so it takes the shared Route. When every strategy reads a custom header, there is no shared Route, and a request without that header matches nothing. Kong keeps one plugin of a name per Route. A Route therefore keeps the first strategy of each plugin type. Two `openid-connect` strategies on one header, or two `key-auth` strategies, get a `ROUTING_CONFLICT` warning that names them, and the callers of the later ones are refused. Each auth plugin falls back to the `budget-status-anonymous` Consumer, which has no plugins. A request without a credential then reaches the plugin and is not blocked. Without an auth plugin or a global authentication policy, a `BEHAVIOR_MAY_DIFFER` warning flags that every request gets 401. The warning needs at least one enabled model that converted. A gateway with no such model keeps the endpoint without the warning. The plugin answers 403 to a caller without a Kong Identity principal. So each auth strategy on a Route, and a global authentication policy that no Route plugin of the same type replaces, gets a `BEHAVIOR_MAY_DIFFER` warning when it does not set `config.principals.enabled: true`. `options.timeout` (100–5000 ms) lowers to the plugin's `config`. An out-of-range `timeout` leaves the endpoint out with a `CONFIG_FIELD_INVALID` error. A header Route name replaces each run of characters outside `[A-Za-z0-9]` with `-`, uses `header` when nothing is left, and adds `-2`, `-3` on a clash. The endpoint is also left out with a `CONFIG_FIELD_INVALID` error when another entity of the output already has the name of its Service (`budget-status`), one of its Routes (`budget-status`, `budget-status-well-known`, `budget-status-<header>`) or its fallback Consumer (`budget-status-anonymous`). A top-level Route `budget-status-well-known` (`GET ~/\.well-known/budget-status/?$`, no auth) answers 307 with `Location: /v1/account/budgets` through `request-termination` and `response-transformer`. Both paths are regex-anchored, because their plugins end the request and must not answer the paths below it. Requires AI Gateway 2.4+. Revert lifts the `budget_status` options back and drops the auth plugins of the budget Routes. |
| MCP Server / Agent `config.certificates`, `config.ca_certificates` | Set the generated Service's `client_certificate` and `ca_certificates` to the IDs of the named Certificate and CA Certificates. A Service presents one client certificate, so only the first entry of `certificates` is used. A referenced entity without an `id` gets the `id` that `db-less` mode derives for it. The fields are ignored with a warning if the Service URL is not `https`, because Kong rejects them there. An unknown name warns and is dropped; `-strict` makes it an error. |
| Policy | Kong plugin (`name` = policy `type`, config passed through). `global: true` -> one top-level plugin; otherwise instantiated per referencing entity. |
| Policy `ai-auto-mode-safeguard` | Requires AI Gateway 2.5+. `config.classifier_model` names a model of the document. The converter removes it and sets `config.type` and `config.llm` from the only target of that model. `llm` holds `model` (provider, name, options) and the provider credential, without `allow_override`. A model with `capabilities: [decisions]` alone gives `type: decision` and needs an `openai` target. Any other model needs `generate` (or `*`) and gives `type: chat`. Without `classifier_model`, the data plane judges with the session model, and the plugin has no `type` or `llm`. The plugin carries the tag `ai-gateway-classifier-model:<name>`, which revert reads to restore `classifier_model`. The policy is left out with an error when `classifier_model` names no model, a type `api` model, a passthrough model, a model with zero or several targets, or a model whose provider takes the client credential (token vault, bedrock client key). It is also left out when `config.type` or `config.llm` is set, or when it sets the settings record of the other judge type (`chat` or `decision`). See [AG-2700](https://konghq.atlassian.net/browse/AG-2700). |
| Datastore | Not a standalone entity. Referenced by name from a Policy's `datastores` field, or from a Model's `datastores` field, where each entry carries a `purpose` (`semantic-balancer`, the default, or `session-affinity`; one entry per purpose); its `config` is merged into that policy's plugin config at a path fixed by the plugin's type (`config.redis` for most; `config.storage_config.redis` for `acme`; `config.resources.cache.redis` for `datakit`; `config.vectordb.<redis\|pgvector>` for the VectorDB family, sub-block and `strategy` chosen by the Datastore's `type`). On a Model, `semantic-balancer` requires the `semantic` balancer and replaces the connection sub-block of ai-proxy-advanced `config.vectordb` (the model keeps its own `dimensions`/`distance_metric`/`threshold`; only `redis-ee` or `vectordb` types are accepted). `session-affinity` requires `config.balancer.session_affinity.storage.type: redis`, works on any balancer except `consistent-hashing`, replaces `config.conversation_state.redis`, and accepts only the `redis-ee` type. Rejected if the plugin type doesn't support a Datastore, or if the Datastore's `type` isn't one that plugin accepts. An unknown reference gives an `UNDEFINED_REFERENCE` error, and the Policy or Model converts without the connection. |
| Auth Strategy | Kong authentication plugin (`name` = strategy `type`: `key-auth` or `openid-connect`, config passed through) on the route of each entity whose `access.auth_strategies` references it, with `config.anonymous` pointing at a synthesized `anonymous` consumer that a `request-termination` plugin rejects with a 401. A model route with one auth strategy has no `anonymous` fallback: the auth plugin rejects the request itself. Models with different auth-strategy sets never share a route. On an agent or an MCP server, an `openid-connect` plugin that hides credentials (`hide_credentials` true or unset) gets `upstream_access_token_header: null` when the strategy does not set it, so the caller's access token stays at the gateway. The data plane default `authorization:bearer` would send the token to the upstream. A model keeps the default, because a model upstream can check the caller's token. A route with a Token Vault also keeps the default, because the Token Vault reads the token from that header. |
| Consumer | Consumer (`username` = name, `custom_id`), `groups` membership, nested `keyauth_credentials`, scoped policy plugins. |
| Consumer Group | `consumer_groups` entry + scoped policy plugins. |
| Credential | `keyauth_credentials` nested under the consumer (`key` from `api_key`, `ttl`). |
| Vault | `vaults` entry (`prefix` = name, `name` = backend type, config passed through). |
| CA Certificate | `ca_certificates` entry (`cert`, `cert_digest`); `name` preserved as an `ai-gateway-name:` tag (Kong's entity has no name field). |
| Certificate | `certificates` entry (`cert`/`key` and the optional `cert_alt`/`key_alt` pair passed through). Kong certificates have no `name`, so the source name is not represented in the output; in `db-less` mode it still seeds the generated `id`. |
| SNI | Nested under its referenced Certificate's `snis` list (`hostname` → `name`, `labels` → `tags`); decK's file format has no standalone SNI entity. The SNI's own `name`/`display_name` have no Kong counterpart and are dropped. In `db-less` mode SNIs become a top-level `snis` entry referencing the certificate's generated `id`. |
| Model with `capabilities: ["*"]` or `formats: [{type: "*"}]` | `*` selects each endpoint that at least one target supports, and a list with `*` ignores its other values. `*` in `formats` never selects `passthrough`. `*` in `capabilities` also selects an endpoint only when `config.route.protocols` include a protocol of its transport: `realtime` needs `ws` or `wss`, and other endpoints need `http` or `https` (no protocols means Kong's default `http` and `https`, so no `realtime`). `*` gives no issue for what it leaves out, but a model whose protocols leave out every endpoint fails with `CONFIG_FIELD_INVALID` on `config.route.protocols`; see "Route protocols" in `docs/decisions/00230-support-setting-formats-and-capabilities-all.md`. Revert writes the explicit lists, never `*`. |
| Model with `formats: [{type: passthrough}]` | Requires AI Gateway 2.2+. **One route on the bare base path** (every method, no endpoint suffix), whatever `capabilities` it declares — `[]` is fine — with one route-scoped `ai-proxy-advanced` whose targets carry `route_type: passthrough` and no `model_alias`; `llm_format` is the provider's native format (openai for providers without their own). No `ai-model-selector`, no video lifecycle routes, and the model's policies/ACLs are route-scoped rather than `model:`-scoped, since nothing can select an `ai-models` row for a body of unknown shape (the row is still emitted). No `anthropic_version` default is applied. |
| Model with `config.balancer.algorithm: intelligent` | Requires AI Gateway 2.4+; an older release reports `UNSUPPORTED_IN_MIN_RUNTIME_VERSION` and leaves the model out. `cost_quality_tradeoff` is an object `{type, value}`. Its `type` becomes the ai-proxy-advanced number: `cost` is 0.4, `balanced` is 0.7 (also the default, because the plugin requires a value), `quality` is 1. `type: custom` takes `value`, a whole number from 0 to 100: the `weighted` strategy (also when `strategy` is not set) gets `cost_quality_tradeoff` = the value / 100, and the `margin` strategy gets `margin` = the value (and the `balanced` `cost_quality_tradeoff`, which it does not read). A string or number `cost_quality_tradeoff`, an unknown `type` or field, `custom` without a whole `value` from 0 to 100, a `value` with another type, or a `custom_cost_quality_tradeoff` field leaves out the model. A null `value` counts as none. The classifier `auth.headers[0]` becomes `classifier.auth.header_name` and `header_value`. Later headers and other auth fields such as `params` give a `CONFIG_FIELD_DROPPED` warning. The plugin has no `version`: it is dropped, and an unknown `version` leaves out the model. `strategy` (`weighted` or `margin`) passes through, and another value leaves out the model. The API has no `margin`: for `strategy: margin` the `cost_quality_tradeoff` preset sets it (`cost` 20, `balanced` 10, `quality` 0). A model `margin` leaves out the model. Revert always writes the object form. It drops `margin` when the preset gives it, and otherwise writes it as `{type: custom, value}`. For the weighted strategy, revert writes a `cost_quality_tradeoff` that no preset gives as `custom`, the number times 100. A margin or a number times 100 that is more than 1e-9 from a whole number becomes the nearest whole number, with a warning that names both (12.5 becomes 13, 0.333 becomes 33). A margin outside 0 to 100 is dropped. A number that no `cost_quality_tradeoff` gives, such as a weighted number outside 0 to 1, is dropped with a warning. A model without a `classifier` is left out. |
| Model list | From `min_runtime_version` 2.4, one list route per base path, list format, route rules, auth strategy set and shared Route, with a route-scoped `ai-models-list` plugin. The `openai` list is at `<base>/models` and the `anthropic` list is at `<base>/v1/models`. The path is anchored (`~<path>/?$`), so the route answers the list path alone. The route takes `GET` and `OPTIONS`, the hosts, headers, SNIs, sources, destinations and protocols of the model routes, and their auth plugins. Each alias gets one entry with its format, the `provider` values of its targets as `providers`, and the model's `access.acls` as `access`. Type `api`, passthrough, realtime, lifecycle, Gemini Interactions and OpenAI-format Bedrock mantle routes are not listed. `config.model.listed: false` keeps a model off every list. Its `ai-proxy-advanced` plugins carry the `ai-gateway-model-unlisted` tag, which revert reads. An enabled agent route that answers `GET` on a list path keeps it: the converter makes no list there and warns with `ROUTING_CONFLICT`. An access rule whose CEL reads the request (`http.`, `net.`, `route.`, `service.`, `kong.ctx.shared`) gets a `BEHAVIOR_MAY_DIFFER` warning. The list of models on a Route is named `<route name>-<format>-models` and carries the Route tag. Below 2.4, no list is made, and an explicit `config.model.listed` gets an `UNSUPPORTED_IN_MIN_RUNTIME_VERSION` warning. Revert drops list routes. |
| Model `policies`/`acls` | Top-level plugins scoped to the `ai-models` entity via a `model:` FK. When a policy's plugin type has a static Kong priority above `ai-model-selector`'s (`aimap.OutranksModelSelector`, e.g. `pre-function`), the route's `ai-model-selector` gets `ordering.before.access` with that plugin name. A `response-transformer` or `response-transformer-advanced` policy is emitted as a cloned plugin (`cloned_plugins`) at priority 766 so it runs after `ai-proxy-advanced`. See "Assumptions and limitations" below. |
| Agent `access.acls` | Kong `acl` plugin on the agent's Route. |
| `labels` | `tags` flattened to sorted `key:value` strings. |

### Capability → endpoint

A model's `capabilities` choose which routes are created. The mapping (path,
methods, `route_type`, `genai_category`) is defined per provider section in
`convert/endpoints.go`, derived from `ref/supported-endpoints.md`. Loose
spellings are normalized (`chat`→`generate`, `batch`→`batches`); bare `audio`
fans out to speech/transcription/translation. Native formats (bedrock, gemini)
emit regex routes (`~/ai/...`); capabilities that share an upstream
endpoint (e.g. bedrock embeddings/image/audio → `/invoke`) collapse into one
route with multiple targets. Bedrock `video` has its own route, on
`/async-invoke`, with the model id in the body. A tagged companion route
serves the job poll, which carries no model.

Most capabilities map to a single canonical endpoint, but a few are reachable
through more than one and get a route per endpoint: bedrock `generate` emits
both `bedrock-converse` (Converse) and `bedrock-invoke` (InvokeModel), each
carrying the model's target(s). Likewise every gemini capability is served on
both its Gemini API path and its Gemini Enterprise path (e.g. `gemini-generate`
and `gemini-enterprise-generate`), whichever provider type serves it; the Gemini
Enterprise-only
image (`:predict`), video (`:predictLongRunning`) and rerank (`:rank`)
capabilities are available to gemini-format models too. These extra endpoints live in the capability's
own `internal/aimap.EndpointTable` entry, as `EndpointEntry.Secondary`
alongside the canonical `Primary` spec — read both together via
`aimap.EndpointsFor` / `aimap.SectionEndpoints` — never look up a capability's
endpoint(s) any other way, or the two directions can drift. Bedrock's invoke
spec for `generate` is reused verbatim from `audio/speech` (the same
endpoint), so a model declaring both capabilities gets only one
`bedrock-invoke` route/target, not two; see "Multi-modal routes" below for the
resulting revert-side ambiguity.

## Reverse direction (decK → AI Gateway)

The `revert` package lifts a decK config back into the entity model. It is
**best-effort generic**: recognition is by AI plugin (`ai-proxy-advanced`,
`ai-mcp-proxy`, `ai-a2a-proxy`) anywhere in the config, with the forward
converter's conventions (route names, `ai-models` entries) used as hints when
present. Converter-produced configs round-trip byte-for-byte
(`revert/roundtrip_test.go` enforces this for every forward golden case).

How Kong entities come back:

- **ai-proxy-advanced routes → Models.** Targets group into one Model per
  `model_alias` (the `ai-models` entry supplies the name); capabilities are
  recovered from the route name / `route_type` / `genai_category` / path shape
  via the shared endpoint table, and the base path is recovered from the route
  path. Alias-less targets fall back to positional `ai-models` matching, then
  the route name.
- **Providers are synthesized** from each target's auth/options (deduped by
  fingerprint) since Kong has no standalone provider entity. Names derive from
  the vault prefix in the credential (`openai-env`) or a per-type counter.
- **ai-mcp-proxy → MCP Servers**, **ai-a2a-proxy → a2a Agents** (tagged
  `aigw:http-agent-upstream-auth` → http Agents with upstream auth), plain
  services with routes → **http Agents**. On an MCP route, an `ai-mcp-oauth2`
  plugin → `access.metadata` + a synthesized openid-connect auth strategy (the
  `.well-known` path is stripped back off the route). An `openid-connect`
  plugin carrying a `protected_resource_metadata` block → `access.metadata` +
  a synthesized strategy lifted verbatim (the forward lowering, reverted by the
  block's presence; the converter-forced `auth_methods: [bearer]` is omitted).
  Plain `key-auth` / `openid-connect` → `access.auth_strategies`.
- **`key-auth` / `openid-connect` plugins → Auth Strategies**, deduped by
  (type, config minus the synthesized `anonymous` fallback) and named
  `<type>-<n>` (`openid-connect-1`), emitted under `auth_strategies:` and
  referenced from the owning entity's `access.auth_strategies`. An
  `upstream_access_token_header: null` on an agent or MCP `openid-connect`
  plugin that hides credentials is left out, because convert adds it.
- **`certificates` → Certificates**, passed straight back through. Kong has no
  certificate name, so one is synthesized positionally (`certificate-1`); the
  name is absent from the decK output, so this never changes a round trip.
- **Service `client_certificate` / `ca_certificates` → `config.certificates` /
  `config.ca_certificates`** on the MCP Server or Agent. Each ID becomes the
  name of the matching reverted Certificate or CA Certificate.
- **Certificate `snis` → SNIs**, one AI Gateway SNI per nested entry. Both the
  SNI name and its `certificate` reference are synthesized positionally
  (`sni-1`, `certificate-1`, ...), so this never changes a round trip either.
- **Unknown plugins → Policies** (global when top-level and unscoped, otherwise
  referenced from the owning entity); `acl` plugins → `acls`. A converter-emitted
  clone name (`response-transformer-post-ai`,
  `response-transformer-advanced-post-ai`) comes back as the plugin type it
  copies, since the AI Gateway model has no clone.
- **Anything unconvertible is warned about and dropped**; `-strict` makes those
  drops fatal.

Lossy by design (the forward direction never emits them): `display_name`,
`enabled`, original provider names, certificate names, SNI names, capability
spellings (`chat` comes back as `generate`; bare `audio` stays fanned out),
and `formats` beyond the first.

## Assumptions and limitations

- **`ai-models` / `ai-model-selector`.** Output uses the `ai-models` entity and
  `ai-model-selector` plugin shown in `ref/examples/models/`. If your decK/Kong
  build doesn't recognize these yet, sync the rest and add them when available.
- **Shared gateway Service.** All model routes nest under one `ai-gateway`
  Service with the nominal url `http://ai-gateway.upstream.local`;
  `ai-proxy-advanced` overrides the real upstream per target.
- **Model-scoped response transformers use a cloned plugin.** `ai-proxy-advanced`
  writes the response body in `body_filter` at priority 770. Kong applies
  `ordering` in the access phase only, so a `response-transformer` at 800 writes
  the body first and `ai-proxy-advanced` then overwrites it. The converter emits a
  `response-transformer` / `response-transformer-advanced` model policy as a clone
  (`cloned_plugins`, priority 766), and the plugin references the clone, so the
  transformer runs after `ai-proxy-advanced` in every phase. This needs AI Gateway
  2.1 or newer; below that the policy keeps its static priority, loses its body
  change, and gets a `BEHAVIOR_MAY_DIFFER` warning. Only a `type: model` body
  model is cloned: a `type: api` model (including one that lists `video`) and a
  passthrough model receive the body unchanged from `ai-proxy-advanced`, so their
  transformer keeps its static priority. Two remaining limits:
  - `response-transformer` cannot decode the gzip body that `ai-proxy-advanced`
    produces for a client that accepts gzip, so its body change only applies to
    clients without gzip. The converter warns; use
    `response-transformer-advanced`, which inflates and deflates the body itself.
  - A **global**, **consumer-** or **consumer-group-scoped** response
    transformer is not cloned. One instance serves every route of that scope, so
    reordering it would affect routes with no `ai-proxy-advanced`. Attach the
    policy to the model instead; the converter warns when it sees the
    combination.

  Agent and MCP Server scopes need no clone: `ai-a2a-proxy` (819) and
  `ai-mcp-proxy` (820) run before the transformer at 800, so the transformer
  writes the body last there.

  The output now carries `cloned_plugins`, which changes the deploy
  prerequisites. Kong requires a paid license for plugin cloning, and decK needs
  `--include-plugin-definitions` (or `_info.include_plugin_definitions: true`)
  and a release that supports it, otherwise `deck gateway sync` rejects the
  file. Clones are not workspace-scoped, so every workspace shares the one
  global clone definition. Revert maps a converter-emitted clone back to
  the plugin type it copies, so the policy round-trips.
- **Realtime routes use WebSocket.** Kong selects its WebSocket proxy path from
  the Service protocol, so `realtime` routes nest under a second
  `ai-gateway-websocket` Service (`ws://ai-gateway.upstream.local`). They use
  `ws`/`wss` (an authored `http`/`https` maps to `ws`/`wss`) and no methods,
  and each model gets its own realtime route. `ai-model-selector` does not run
  on WebSocket, so the realtime route's `ai-proxy-advanced`, policy, ACL, and
  auth-strategy plugins are route-scoped and carry the route's `protocols`, and
  its targets carry no `model_alias`. Policy plugins whose schema rejects
  `ws`/`wss` (every AI policy plugin, such as `ai-prompt-guard`) are left off
  the realtime route with a warning; they still apply to the model's HTTP
  routes. The anonymous consumer's `request-termination` cannot run on
  WebSocket either, so a realtime auth plugin has no `anonymous` fallback, a
  model with more than one auth strategy cannot declare `realtime`. A global
  authentication policy cannot protect a WebSocket route either, so it leaves
  out every model with the `realtime` capability. The global policy stays.
- **Mostly one endpoint per capability.** Each (section, capability) maps to an
  `aimap.EndpointEntry` with a primary canonical endpoint, plus any secondaries
  in its `Secondary` field (currently just bedrock `generate`, also served by
  `/invoke`). `rerank` has no OpenAI-format `route_type` (native-only) and
  falls back to `llm/v1/chat`.
- **Multi-modal routes.** When several capabilities share one upstream endpoint
  (e.g. bedrock `/invoke`), the route's `genai_category` is taken from the first
  contributor (a plugin-level field can hold only one value). Bedrock's
  `generate` invoke spec is identical to `audio/speech`'s, so on revert a
  `bedrock-invoke` route/target with no other distinguishing signal comes back
  as `audio/speech` (alphabetically first), even if it was originally created
  by a `generate` capability — see `convert/testdata/58_bedrock_generate_and_speech`.
  This never breaks round-tripping a converter-produced config, since re-
  converting the recovered model reproduces the same route/target either way.
  Bedrock `video` is not in that group: its `bedrock-async-invoke` route name
  tells it apart on revert. The tagged `bedrock-async-invoke-lifecycle` route
  is ignored on revert.
- **Bedrock mantle targets.** A `bedrock` target with `endpoint_type: mantle`
  serves only the `llm/v1/chat`, `llm/v1/responses`, and `llm/v1/files` route
  types, in the `openai` or `anthropic` format. It therefore gets only the
  `openai` `generate`, `agentic`, and `files` endpoints and the `anthropic`
  `generate` endpoint. On any other endpoint of the model the target is left
  out with a `BEHAVIOR_MAY_DIFFER` warning. The model fails when no target
  serves a capability. The `bedrock` format has no `responses` endpoint. The
  data plane rejects `llm/v1/responses` for it.
  An `openai` route with a mantle target also has the `/v1` and `/openai/v1`
  paths: for example `<base>/chat/completions`, `<base>/v1/chat/completions`
  and `<base>/openai/v1/chat/completions`. Runtime targets on the route are
  reachable on all three paths. The Responses lifecycle route gets the same
  prefixes. When another route of the same model has one of these paths, only
  one route keeps it, with a `BEHAVIOR_MAY_DIFFER` warning. The `openai` route
  keeps the path when it serves every target and method of the other route.
  Otherwise the other route keeps it. All of this requires AI Gateway 2.4+.
  An older release serves a mantle target under the two prefixes only, so the
  target gets its own `openai` route, apart from the runtime targets of the
  model. The lifecycle route keeps its one path there, and a path that two
  routes of the model have stays on both.
- **Provider Token Vault.** A Model Provider's top-level `token_vault`
  (`provider`, optional `subject_token_type`, `credential` and `cache`) plus
  exactly one `token-vault` datastore lowers to a `token-vault-exchange`
  plugin. The plugin has the scope of the model's `ai-proxy-advanced` (route,
  plus the `ai-model` FK for each alias). The datastore supplies `directory`
  and `storage`, and adds the `/_vault` callback route. A `directory` set on
  the provider's `token_vault` is ignored with a warning when the datastore
  supplies one. Hard errors, which
  leave out the model: credentials in `config.auth` on the same provider,
  targets of one model that do not share the same token vault, `type: api`
  models on one route with different token vaults, a WebSocket capability, and
  an embeddings provider with `token_vault`. The video lifecycle route gets the
  same plugin as the model's video route. Convert-only: revert does not lift
  the plugin yet.
- **Credentials.** Only `api-key` (`keyauth_credentials`) is generated; other
  credential types are warned about and skipped.
- **High-priority model policies reorder `ai-model-selector`.** A model
  policy can outrank `ai-model-selector`, for example `pre-function`. Without
  reordering, it runs before Kong sets `ngx.ctx.ai_model`, so Kong skips it.
  An `ordering` block on the model-scoped policy has no effect. Kong reads
  `ordering` before the model is known, and a model-scoped config is not
  visible then. The converter adds the policy's plugin name to the route's
  `ai-model-selector` `ordering.before.access` instead. Side effects:
  - `ordering` matches plugin names, not instances. On that route, every
    instance of the named plugin runs after `ai-model-selector`. This
    includes instances that are not model-scoped.
  - Plugins on that route that the rule does not name can then run after
    `ai-model-selector`. Authentication is not one of them. When the route
    has auth strategies, the converter also adds the auth plugins to
    `ordering.after.access`. So an unauthenticated request gets its 401
    before `ai-model-selector` reads the body and before the policy runs.
    Kong orders by plugin name. An auth strategy must have type `key-auth`
    or `openid-connect`, and a model policy cannot have either type, so no
    plugin name is in both lists.
  - A model route with one auth strategy has no `anonymous` fallback. The
    auth plugin rejects the request itself, so `request-termination` stays
    out of the ordering. A model-scoped `request-termination` policy (for
    example, one that blocks a model) keeps its low priority and runs after
    `ai-model-selector`.
  - A route with more than one auth strategy needs the fallback: a request
    passes when any strategy accepts it. Only the `anonymous` consumer's
    `request-termination` then rejects it, so the converter also adds
    `request-termination` to `ordering.after.access`. A model-scoped
    `request-termination` policy on that route is then skipped: Kong checks
    it before the model is known. The converter warns about it. Scope it to
    the route or globally instead.
  - Any `ordering` in a workspace turns on dynamic plugin ordering for the
    whole workspace. Dynamic ordering needs an Enterprise license.
  - A user `ordering` that puts a plugin before `ai-model-selector` makes a
    cycle. Kong then logs an error and uses the static priorities.

  `e2e/testdata/pre_function_model_ordering`,
  `e2e/testdata/pre_function_model_ordering_auth`, and
  `e2e/testdata/model_scoped_request_termination_auth` prove this against a
  real gateway.
- **MCP upstream.** Passthrough MCP servers without an `upstream_url` get a
  placeholder host and a warning.
- **Upstream auth.** Agents and MCP Servers carry `config.upstream.auth` (AWS
  SigV4, `type: aws`), which maps to the `ai-a2a-proxy` / `ai-mcp-proxy` `auth`
  record (`provider: aws_iam`, nested `aws_iam` options). An unsupported auth
  type leaves out the agent or MCP server with an error. The plugin's `aws_iam.bearer_token` has no AI
  Gateway representation, so the reverse direction warns and drops it.
- **Token Vault.** An MCP Server's top-level `token_vault` lowers to the
  `ai-mcp-proxy` `auth` record (`provider: token_vault`, nested `token_vault`
  options). The fields are `provider` (required), `subject_token_type`,
  `credential` (`inbound` and `outbound`, each with `location`, `name` and
  `prefix`), and `cache` (copied verbatim). An empty `prefix` stays empty, so
  the plugin default `Bearer ` does not apply. `token_vault` and
  `config.upstream.auth` are mutually exclusive (both lower to the same plugin
  auth record) — declaring both is a hard error.
  A `token_vault` also needs exactly one `token-vault` datastore, referenced
  by `datastores: [{name: ...}]`. A missing or unknown reference leaves out the
  server with an error. The datastore's `config.directory` becomes
  `auth.token_vault.directory`; a `directory` set on the server's
  `token_vault` is ignored with a warning when the datastore supplies one.
  The other `config` keys go under
  `auth.token_vault.storage`, together with `backend: konnect`.
  The first server that uses a datastore also adds one top-level
  `token-vault-callback-handler` route (`/_vault`, `http` and `https`) with
  the same `directory` and `storage`. Model providers share the same route.
  Two entities with different datastores conflict, because one route cannot
  serve both. The route is removed again when a conversion-only server is
  dropped and no other server or model provider uses a Token Vault. Revert lifts `directory` and `storage` (without `backend`) back into
  a `token-vault` datastore, shared by servers with the same connection, and
  does not read the callback route. The whole feature round-trips through
  `revert/roundtrip_test.go`.
- **Auth strategy Token Vault.** An `openid-connect` auth strategy takes at
  most one `token-vault` datastore. When the first used strategy carries the
  datastore of the callback route, convert adds a second route,
  `token-vault-callback-handler-initiate` (`/_vault/callback/initiate`),
  with its own `token-vault-callback-handler` and `openid-connect` plugin,
  and the callback handler binds each enrollment to the principal that
  starts it. Any other strategy gets a `CONFIG_FIELD_IGNORED` warning.

  The `openid-connect` plugin exists only on the initiate route; `/_vault`
  stays open, because the state cookie protects the completion's single-use
  code. The initiate plugin gets `hide_credentials: false`,
  `upstream_access_token_header: authorization:bearer`,
  `preserve_query_args: true`,
  `authorization_cookie_path: /_vault/callback/initiate`,
  `login_action: redirect` (any other value makes the handler's 302 drop
  the session cookie), `login_methods: [authorization_code]`,
  `login_tokens: []` (the plugin default would append the signed id token
  to the redirect URL fragment), and an
  explicit `auth_methods: [session, authorization_code]`. A public client
  (no `client_secret`, no own value) gets `token_endpoint_auth_method:
  none`. `anonymous`, `login_redirect_uri`, `redirect_uri` and the
  session-cookie path and same-site fields are removed, and each removed
  or replaced field reports one issue. With no `redirect_uri` the plugin
  derives the redirect URI from the request, so the authorization server
  must know `<origin>/_vault/callback/initiate`.

  `token_vault.enable_credential_manager: true` requires the datastore and
  runtime 2.3. It also adds the callback route and two
  `token-vault-credential-manager-<strategy>` routes on `/vuc/<strategy>`
  and `/vuc/<strategy>/login`, each also carrying the
  `token-vault-credential-manager` plugin.

  The page route (`/vuc/<strategy>`) serves the plugin page and does no
  authentication of its own. Its plugin gets `auth_methods: [session]` and
  `anonymous: token-vault-credential-manager-anonymous`, a synthesized
  Consumer with no request-termination plugin: a failed session passes
  through, so the credential manager serves its login page to an anonymous
  caller and its connectors page to a signed-in one, and its data endpoint
  rejects anonymous callers itself. It also gets
  `logout_query_arg: logout` and carries no `redirect_uri`.

  The login route (`/vuc/<strategy>/login`) starts the browser login. Its
  plugin gets `auth_methods: [session, authorization_code]` and an
  `authorization_cookie_path` that must reach the path the exchange
  completes on. A strategy-set absolute `redirect_uri` sends the exchange
  to that URI, so the cookie path becomes the redirect URI's path; the
  caller manages the route that serves it out of band, and the plugin also
  gets `login_action: redirect` with
  `login_redirect_uri: <redirect origin>/vuc/<strategy>`,
  `login_methods: [session, authorization_code]` and `login_tokens: []`
  (the plugin default would append the signed id token to the redirect
  URL fragment), so a fresh login and a signed-in visit both bounce back
  to the page instead of serving the plugin page under `/login`. A public
  client also gets `require_proof_key_for_code_exchange: true`. Without a
  `redirect_uri` the plugin derives the redirect URI from the request,
  the exchange completes on the login route itself, and the authorization
  server must know `<origin>/vuc/<strategy>/login`.

  The entity `openid-connect` plugin keeps the strategy config. On a route
  with a Token Vault plugin, `hide_credentials` is set to `false` with a
  `CONFIG_FIELD_OVERRIDDEN` warning. The Token Vault reads the subject token
  of the caller from the request.

  Known limitation: `openid-connect` reads `token_endpoint_auth_method` only
  on a grant token request. A session refresh does not pass it, so a public
  client's session ends when its access token expires. A refresh token
  needs the `offline_access` scope, which convert never adds; set it on
  the strategy.
- **MCP rate limiting.** An MCP Server's top-level `rate_limiting` (`limits[]`
  with `method` or `tool`, `limit`, `window_size`) is copied 1:1 to the
  `ai-mcp-proxy` `config.rate_limiting` and round-trips in both directions. It
  requires runtime 2.3 and is valid only on `conversion-listener` and
  `passthrough-listener`. On any other type, convert leaves out the MCP server
  with an error, and revert drops the field with a warning. The plugin
  validates the values.
- **MCP OAuth2.** MCP `access.auth_strategies` / `access.metadata` round-trips
  in both directions. An openid-connect strategy attached to an MCP server with
  metadata lowers to the `openid-connect` plugin itself. It requires
  `min_runtime_version` 2.3, the first release whose `openid-connect` plugin
  has `protected_resource_metadata`. Below 2.3 the MCP server is left out with
  an `UNSUPPORTED_IN_MIN_RUNTIME_VERSION` error. The strategy config is carried verbatim (the
  `principals` block included, so Kong Identity principal lookup reaches the
  MCP ACLs), the metadata becomes the plugin's `protected_resource_metadata`
  block (which the plugin serves as RFC 9728 discovery), and `auth_methods` is
  forced to `[bearer]` (warned when the strategy asks for more; interactive
  flows would break the MCP authorization challenge). Metadata without a
  strategy keeps the `ai-mcp-oauth2` plugin, so discovery is served in all
  cases. An MCP server whose ACL attribute type is `oauth_access_token` reads
  the token claims under `kong.ctx.shared.ai_mcp_oauth2`, which
  `ai-mcp-oauth2` always publishes and `openid-connect` publishes from 2.3.
  When the route's auth plugin is neither of these, for example `key-auth` or
  a plain `openid-connect` plugin below 2.3, the server converts with a
  `BEHAVIOR_MAY_DIFFER` warning: the ACL has no claims to match and denies
  every request. Under `token_vault` the plugin gets `hide_credentials: false`
  (warned when the strategy set `true`).
- **Reverting `ai-mcp-oauth2`.** Convert lowers an auth strategy only onto
  `openid-connect`, but revert still lifts a hand-written `ai-mcp-oauth2`
  plugin into `access.metadata` plus a synthesized openid-connect strategy.
  These plugin fields go back onto the strategy: `client_id`,
  `client_secret`, `client_alg`, `client_auth`, `introspection_endpoint`,
  `mtls_introspection_endpoint`, `cache_introspection`, `jwks_endpoint`,
  `jwt_claims_leeway` (→ `leeway`), `ssl_verify`, `consumer_by`,
  `consumer_claim` (→ `consumer_claims`), `consumer_optional`,
  `consumer_groups_claim`, `consumer_groups_optional`, `credential_claim`,
  `keepalive`, `timeout`, `http_version`, and `upstream_headers`. Plugin scalars are re-wrapped
  into one-element arrays. The structured `proxy_config` record goes back to
  OIDC's flat `http(s)_proxy*` / `no_proxy` fields.
  `passthrough_credentials: true` becomes `hide_credentials: false`, and
  `insecure_relaxed_audience_validation: false` becomes `audience_required`
  (`expected_audience`, else the `resource`). `authorization_servers` and
  `scopes_supported` are always attributed to the metadata. The plugin has no
  issuer, so the synthesized strategy has none. Add `issuer` before
  re-converting: convert leaves out an MCP server whose openid-connect strategy
  has no `issuer` (`MISSING_REQUIRED_CONFIG_FIELD`), and otherwise gives an
  `openid-connect` plugin, not `ai-mcp-oauth2`.
- **Labels** are lossy as tags when a value contains `:`.
- **Semantic balancer.** A model with the `semantic` balancer needs
  `config.balancer.embeddings` and a vector store: `config.balancer.vectordb`
  or a `semantic-balancer` datastore. A model that lacks either is left out with
  a `MISSING_REQUIRED_CONFIG_FIELD` error. `ai-proxy-advanced` requires both, AIGW 2.4
  rejects the plugin in its schema, and the data plane then refuses the whole
  config.
- **Passthrough models.** A passthrough model cannot share its base path with
  another passthrough model, be combined with another format, or use the
  `semantic` or `intelligent` balancer. Each leaves out the model with an error. A databricks
  target without `upstream_url` is left out with a warning. Policies that read the normalized LLM shape (guardrails,
  prompt decorators/templates/compressor, RAG injector, semantic cache,
  LLM-as-judge, and `ai-sanitizer` when `anonymize` includes credentials,
  which is its default) produce a
  warning when attached to the model or global; other AI policies work on raw
  bytes, and consumer/consumer-group policies are not checked. A target whose
  provider has no native `llm_format` (azure, mistral, sagemaker, …) also
  warns: usage and cost extraction may find nothing. Revert recovers the model
  with no `capabilities`.

## Community

Please review our [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) for community guidelines.
