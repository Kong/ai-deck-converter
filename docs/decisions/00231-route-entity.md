---
description: Convert the Route entity and config.route.ref to Kong routes
approvers:
  - team-koko
tags:
  - convert
  - revert
  - routes
  - models
jira: https://konghq.atlassian.net/browse/KOKO-XXXX
---

# Motivation
[motivation]: #motivation

Each model, MCP server, and agent has its own `config.route`. Entities that
share matchers must repeat them. The data plane then sees many routes with the
same matchers, and the converter gives a `ROUTING_CONFLICT` warning for each.

A top-level `routes` entity lets many entities share one set of matchers. This
RFC makes the converter lower the Route entity and `config.route.ref`.

The AI Gateway design is in the RFC "Route entity" of the AI Gateway team, in
the section "Ai-deck-converter implementation". This record keeps the converter
decisions. Link: TODO add the RFC URL.

# Scope
[scope]: #scope

In scope:

- The `routes` entity and the `config.route.ref` field of models, MCP servers,
  and agents.
- Cardinality rules V1 to V6 and V11.
- Names, tags, and provenance of the Kong routes.
- Revert of the Kong routes to a Route entity.
- `policies` on a Route.

Out of scope:

- Rules V7 to V10. They apply to the API only.
- Access and auth strategies on a Route.

# Guide-level explanation
[guide-level-explanation]: #guide-level-explanation

```yaml
routes:
  - name: chat
    config:
      paths: [/ai]
      hosts: [ai.example.com]
models:
  - name: gpt
    config:
      route:
        ref: chat
```

The model uses the matchers of Route `chat`. A model can set
`config.route.model` next to `ref`. Any other route field next to `ref` is an
error.

# Reference-level explanation
[reference-level-explanation]: #reference-level-explanation

## Resolve pass

`resolveRoutes` in `convert/routes.go` runs once after `buildRegistries`. It
changes `c.src`, so it cannot run inside the repeated model pass. It does
these steps in order:

1. Check each Route. A duplicate name, or a Route with `config.ref`, is an
   error. A `config.name` gives a warning.
2. Check each `ref`. A ref with matchers next to it is an error.
3. Drop the disabled Routes and the entities that use them, without an issue.
4. Claim each Route in the order that `run` converts entities. The first claim
   wins. A later entity that breaks a rule is left out with an error.
5. Replace `config.route` of each entity with a copy of the Route config.

| Rule | Error                                                           |
| ---- | --------------------------------------------------------------- |
| V1   | `ref` names a Route that does not exist                         |
| V2   | entities of more than one type use the Route                    |
| V3   | two MCP servers, or two agents, use the Route                   |
| V4   | two `passthrough` models use the Route                          |
| V5   | a `passthrough` model and a model of another format use a Route |
| V6   | an MCP server uses a Route with no hosts, paths, methods, headers |
| V11  | models on the Route have different auth strategy sets           |

## Output

- A model on a Route adds `route:<name>` to its group key. Its Kong route is
  named `<route>-<section>-<RouteLabel>`. The lifecycle routes follow the same
  rule.
- An MCP server or agent uses the Route name for its Kong route. A name that
  another Kong route has gives an error, and the entity is left out.
- Each Kong route has the tag `ai-gateway-route:<name>`
  (`aimap.EncodeRoute`).
- `route.Source` has kind `route`. `routeOwners` then gives one
  `ROUTING_CONFLICT` warning to the Route, not one to each model.

## Route policies

`policies` on a Route lists policy names. The converter makes each plugin once
for each Kong route of the Route. A reference to an unknown policy, or to an
authentication policy, is an error, and the converter removes it.

The entity wins. The merge key is the plugin type and its priority, after
cloning. An entity plugin replaces a Route plugin with the same key as a whole.
The converter does not merge config.

| Entity | Result |
| ------ | ------ |
| Type `model` model | Both plugins. Kong prefers Route + Model over Route. |
| Type `api` or passthrough model, MCP server, agent | The Route plugin is dropped with `CONFIG_FIELD_OVERRIDDEN`. |
| Model on a video lifecycle route | Route plugins join the model set. Then the first-model check runs. |

An overlap is `CONFIG_FIELD_INVALID` on the entity, and the entity is left out,
in these cases:

- A type `model` policy on a WebSocket route.
- A type `api` or passthrough policy on a Route with other models.
- A custom policy that outranks `ai-model-selector`.
- A `pre-function` Route policy on an MCP server that has a generated gate.

Each Route policy plugin has the tag `ai-gateway-route-policy:<route>`
(`aimap.EncodeRoutePolicy`). Revert takes the tagged plugins of the first Kong
route of the Route and writes them to `policies` of the Route. It cannot lift a
plugin that the converter dropped on every Kong route.

## Revert

`revert/route.go` reads the tag and writes `routes` and `ref`. Routes keep the
order of first appearance in the decK file. A later entity with the same tag
and other matchers keeps its fields inline, and revert warns. Same-route
duplicate aliases cannot revert. Revert merges them and warns, so cases
`174_route_alias_conflict` and `175_route_name_is_alias` skip the round trip.

# Drawbacks
[drawbacks]: #drawbacks

- The resolve pass is a second place that changes `c.src`.
- An entity left out by a rule gives no partial output.

# Rationale and alternatives
[rationale-and-alternatives]: #rationale-and-alternatives

- A resolve pass keeps `convert/model.go`, `mcp.go`, and `agent.go` unchanged
  in their matcher logic. They read an effective `config.route`.
- Tag based revert needs no new decK field.
- Warn-first conflict handling was rejected. The rules V1 to V6 and V11 make
  output that the data plane cannot run.

# Unresolved questions
[unresolved-questions]: #unresolved-questions

- The RFC URL and the Jira ticket.
- The released image for the e2e case `route_models`.
