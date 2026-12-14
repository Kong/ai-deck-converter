package convert

import (
	"fmt"
	"testing"

	"github.com/Kong/ai-deck-converter/internal/aigw"
	"github.com/Kong/ai-deck-converter/internal/aimap"
	"github.com/Kong/ai-deck-converter/internal/kong"
	"github.com/stretchr/testify/require"
)

// budgetStatusService converts src and returns the budget status Service with
// the issues of the run.
func budgetStatusService(t *testing.T, src string) (*kong.Service, []ConversionIssue) {
	t.Helper()
	res, err := Convert([]byte(src), Options{MinRuntimeVersion: aimap.LatestVersion.String()})
	require.NoError(t, err, "convert")
	i := slicesIndex(res.Output.Services, func(s kong.Service) bool { return s.Name == budgetStatusName })
	require.GreaterOrEqual(t, i, 0, "budget status service")
	return &res.Output.Services[i], res.Issues
}

func slicesIndex[T any](items []T, match func(T) bool) int {
	for i := range items {
		if match(items[i]) {
			return i
		}
	}
	return -1
}

func budgetRouteNamed(t *testing.T, svc *kong.Service, name string) *kong.Route {
	t.Helper()
	i := slicesIndex(svc.Routes, func(r kong.Route) bool { return r.Name == name })
	require.GreaterOrEqual(t, i, 0, "route %q", name)
	return &svc.Routes[i]
}

func routePlugin(route *kong.Route, name string) (kong.Plugin, bool) {
	for _, p := range route.Plugins {
		if p.Name == name {
			return p, true
		}
	}
	return kong.Plugin{}, false
}

func routePluginCount(route *kong.Route, name string) int {
	n := 0
	for _, p := range route.Plugins {
		if p.Name == name {
			n++
		}
	}
	return n
}

func conflictIssues(issues []ConversionIssue) []ConversionIssue {
	var out []ConversionIssue
	for _, issue := range issues {
		if issue.Code == RoutingConflict {
			out = append(out, issue)
		}
	}
	return out
}

// twoOIDCModels returns a document with two models, each on its own path, and
// the given strategies.
func twoOIDCModels(strategies string) string {
	return `
budget_status:
  exposed: true
models:
  - name: first
    type: model
    capabilities: [generate]
    formats: [{type: openai}]
    config: {route: {paths: [/first]}}
    targets: [{name: gpt-5.4, provider: p, config: {type: openai}}]
    access: {auth_strategies: [first-sso]}
  - name: second
    type: model
    capabilities: [generate]
    formats: [{type: openai}]
    config: {route: {paths: [/second]}}
    targets: [{name: gpt-5.4, provider: p, config: {type: openai}}]
    access: {auth_strategies: [second-sso]}
model_providers:
  - {name: p, type: openai}
auth_strategies:
` + strategies
}

func TestBudgetStatusWithTwoAuthHeadersExpectsTwoRoutes(t *testing.T) {
	// given
	src := `
budget_status:
  exposed: true
models:
  - name: company
    type: model
    capabilities: [generate]
    formats: [{type: openai}]
    config: {route: {paths: [/company]}}
    targets: [{name: gpt-5.4, provider: p, config: {type: openai}}]
    access: {auth_strategies: [company-sso, company-keys]}
  - name: subscription
    type: model
    capabilities: [generate]
    formats: [{type: openai}]
    config: {route: {paths: [/subscription]}}
    targets: [{name: gpt-5.4, provider: p, config: {type: openai}}]
    access: {auth_strategies: [subscription-sso]}
model_providers:
  - {name: p, type: openai}
auth_strategies:
  - name: company-sso
    type: openid-connect
    config: {issuer: https://company, bearer_token_header_name: "authorization:bearer"}
  - name: subscription-sso
    type: openid-connect
    config: {issuer: https://subscription, bearer_token_header_name: x-kong-id-token}
  - name: company-keys
    type: key-auth
    config: {key_names: [x-api-key]}
`
	// when
	svc, issues := budgetStatusService(t, src)
	// then
	require.Len(t, svc.Routes, 2, "one route per auth set")

	shared := budgetRouteNamed(t, svc, budgetStatusName)
	require.Nil(t, shared.Headers, "the shared route has no header rule")
	oidc, ok := routePlugin(shared, authStrategyTypeOpenIDConnect)
	require.True(t, ok, "shared route keeps the company openid-connect plugin")
	require.Equal(t, "https://company", oidc.Config["issuer"])
	_, ok = routePlugin(shared, authStrategyTypeKeyAuth)
	require.True(t, ok, "key-auth stays on the shared route")
	_, ok = routePlugin(shared, aimap.BudgetStatusPlugin)
	require.True(t, ok, "the shared route serves the budgets")

	sub := budgetRouteNamed(t, svc, "budget-status-x-kong-id-token")
	require.Equal(t, map[string][]string{"x-kong-id-token": {"~*.+"}}, sub.Headers,
		"the subscription route matches on the header it reads")
	require.Equal(t, 1, routePluginCount(sub, authStrategyTypeOpenIDConnect),
		"the subscription route carries only its own plugin")
	oidc, ok = routePlugin(sub, authStrategyTypeOpenIDConnect)
	require.True(t, ok)
	require.Equal(t, "https://subscription", oidc.Config["issuer"])
	_, ok = routePlugin(sub, authStrategyTypeKeyAuth)
	require.False(t, ok, "the subscription route has no key-auth")
	_, ok = routePlugin(sub, aimap.BudgetStatusPlugin)
	require.True(t, ok)

	require.Empty(t, conflictIssues(issues), "distinct headers need no issue")
}

func TestBudgetStatusWithOneSharedHeaderExpectsTheFirstStrategy(t *testing.T) {
	// given
	src := twoOIDCModels(`
  - name: first-sso
    type: openid-connect
    config: {issuer: https://a, bearer_token_header_name: x-kong-id-token}
  - name: second-sso
    type: openid-connect
    config: {issuer: https://b, bearer_token_header_name: x-kong-id-token}
`)
	// when
	svc, issues := budgetStatusService(t, src)
	// then
	require.Len(t, svc.Routes, 1, "two sets on one header share one route")
	route := budgetRouteNamed(t, svc, "budget-status-x-kong-id-token")
	require.Equal(t, 1, routePluginCount(route, authStrategyTypeOpenIDConnect),
		"a route keeps one openid-connect plugin")
	oidc, _ := routePlugin(route, authStrategyTypeOpenIDConnect)
	require.Equal(t, "https://a", oidc.Config["issuer"], "the first strategy stays")

	conflicts := conflictIssues(issues)
	require.Len(t, conflicts, 1, "one issue names the collision")
	require.Equal(t, Warning, conflicts[0].Severity)
	require.Equal(t, issueSource(kindBudgetStatus, budgetStatusName).at("exposed"), conflicts[0].Source)
	for _, want := range []string{`"first-sso"`, `"second-sso"`, "x-kong-id-token", "refused"} {
		require.Contains(t, conflicts[0].Reason, want)
	}
}

func TestBudgetStatusWithTwoAuthorizationStrategiesExpectsTheFirst(t *testing.T) {
	// given
	src := twoOIDCModels(`
  - name: first-sso
    type: openid-connect
    config: {issuer: https://a}
  - name: second-sso
    type: openid-connect
    config: {issuer: https://b, bearer_token_header_name: "authorization:bearer"}
`)
	// when
	svc, issues := budgetStatusService(t, src)
	// then
	require.Len(t, svc.Routes, 1, "the default header takes no extra route")
	route := budgetRouteNamed(t, svc, budgetStatusName)
	require.Nil(t, route.Headers, "the shared route has no header rule")
	require.Equal(t, 1, routePluginCount(route, authStrategyTypeOpenIDConnect))
	oidc, _ := routePlugin(route, authStrategyTypeOpenIDConnect)
	require.Equal(t, "https://a", oidc.Config["issuer"], "the first strategy stays")

	conflicts := conflictIssues(issues)
	require.Len(t, conflicts, 1)
	for _, want := range []string{`"first-sso"`, `"second-sso"`, "share the budget status route", "refused"} {
		require.Contains(t, conflicts[0].Reason, want)
	}
}

func TestBudgetStatusWithTwoKeyAuthStrategiesExpectsTheFirst(t *testing.T) {
	// given
	src := twoOIDCModels(`  - {name: first-sso, type: key-auth, config: {key_names: [x-api-key]}}
  - {name: second-sso, type: key-auth, config: {key_names: [x-api-key-2]}}
`)
	// when
	svc, issues := budgetStatusService(t, src)
	// then
	require.Len(t, svc.Routes, 1)
	route := budgetRouteNamed(t, svc, budgetStatusName)
	require.Equal(t, 1, routePluginCount(route, authStrategyTypeKeyAuth),
		"a route keeps one key-auth plugin")
	keyAuth, _ := routePlugin(route, authStrategyTypeKeyAuth)
	require.Equal(t, []any{"x-api-key"}, keyAuth.Config["key_names"])

	conflicts := conflictIssues(issues)
	require.Len(t, conflicts, 1)
	for _, want := range []string{`"first-sso"`, `"second-sso"`, "refused"} {
		require.Contains(t, conflicts[0].Reason, want)
	}
}

func TestBudgetStatusWithAnUppercaseHeaderExpectsALowercaseRouteName(t *testing.T) {
	// given
	src := twoOIDCModels(`
  - name: first-sso
    type: openid-connect
    config: {issuer: https://a, bearer_token_header_name: X-Tenant-ID}
  - name: second-sso
    type: openid-connect
    config: {issuer: https://b, bearer_token_header_name: x-tenant-id}
`)
	// when
	svc, issues := budgetStatusService(t, src)
	// then
	require.Len(t, svc.Routes, 1, "one header gives one route")
	route := budgetRouteNamed(t, svc, "budget-status-x-tenant-id")
	require.Equal(t, map[string][]string{"x-tenant-id": {"~*.+"}}, route.Headers)
	require.Len(t, conflictIssues(issues), 1, "the same header collides")
}

func TestBudgetStatusWithATakenHeaderRouteNameExpectsAnError(t *testing.T) {
	// given
	c := newConverter(&aigw.Document{}, Options{})
	c.out.Routes = []kong.Route{{Name: "budget-status-x-kong-id-token"}}

	// when
	err := c.checkBudgetStatusNames(issueSource(kindBudgetStatus, budgetStatusName),
		[]string{budgetStatusName, "budget-status-x-kong-id-token"})

	// then
	require.ErrorIs(t, err, errSkipEntity)
	require.Len(t, c.issues, 1)
	require.Contains(t, c.issues[0].Reason, "budget-status-x-kong-id-token")
}

func TestBudgetStatusWithBearerlessAuthMethodsExpectsTheSharedRoute(t *testing.T) {
	tests := []struct {
		name       string
		config     string
		wantHeader bool
	}{
		{"client credentials only", "auth_methods: [client_credentials]", false},
		{"authorization code only", "auth_methods: [authorization_code]", false},
		{"password only", "auth_methods: [password]", false},
		{"session only", "auth_methods: [session]", false},
		{"unset auth methods", "", true},
		{"empty auth methods", "auth_methods: []", true},
		{"mixed with bearer", "auth_methods: [bearer, client_credentials]", true},
		{"introspection reads the header", "auth_methods: [introspection]", true},
		{"userinfo reads the header", "auth_methods: [userinfo]", true},
		{"kong oauth2 reads the header", "auth_methods: [kong_oauth2]", true},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			// given
			extra := ""
			if tc.config != "" {
				extra = "\n      " + tc.config
			}
			src := fmt.Sprintf(`
budget_status: {exposed: true}
models:
  - name: m
    type: model
    capabilities: [generate]
    formats: [{type: openai}]
    config: {route: {paths: [/m]}}
    targets: [{name: gpt-5.4, provider: p, config: {type: openai}}]
    access: {auth_strategies: [sso]}
model_providers: [{name: p, type: openai}]
auth_strategies:
  - name: sso
    type: openid-connect
    config:
      issuer: https://a
      bearer_token_header_name: x-kong-id-token%s
`, extra)

			// when
			svc, issues := budgetStatusService(t, src)

			// then
			require.Len(t, svc.Routes, 1)
			route := svc.Routes[0]
			if tc.wantHeader {
				require.Equal(t, "budget-status-x-kong-id-token", route.Name)
				require.Equal(t, []string{"~*.+"}, route.Headers["x-kong-id-token"])
			} else {
				require.Equal(t, budgetStatusName, route.Name)
				require.Nil(t, route.Headers)
			}
			require.Empty(t, conflictIssues(issues))
		})
	}
}
