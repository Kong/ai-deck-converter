//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	// budgetStatusImage is a build with the budget status plugin.
	budgetStatusImage = "kong/kong-ai-gateway-dev:aigw-master-ubuntu"
	// budgetStatusProxyPath is the budget read the cases call.
	budgetStatusProxyPath = "/v1/account/budgets"
	// wellKnownBudgetPath redirects a client to the budget read.
	wellKnownBudgetPath = "/.well-known/budget-status"
	// konnectImageStatus is what ai-budget-status answers outside Konnect
	// mode. The image needs a control plane to read budgets.
	konnectImageStatus = http.StatusServiceUnavailable
)

func bearer(token string) string {
	return "Bearer " + token
}

// idpToken mints a signed access token that idp accepts.
func idpToken(t *testing.T, idp *idpMock, aud, scope string) string {
	t.Helper()
	claims := map[string]any{
		"iss": idp.URL, "aud": aud, "sub": "e2e-user",
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
	}
	if scope != "" {
		claims["scope"] = scope
	}
	return idp.jwt(t, claims)
}

// idpExpiredToken mints a signed access token that expired an hour ago.
func idpExpiredToken(t *testing.T, idp *idpMock, aud string) string {
	t.Helper()
	return idp.jwt(t, map[string]any{
		"iss": idp.URL, "aud": aud, "sub": "e2e-user",
		"iat": time.Now().Add(-2 * time.Hour).Unix(),
		"exp": time.Now().Add(-time.Hour).Unix(),
	})
}

// adminRoute is the part of a Kong route that the budget cases check.
type adminRoute struct {
	Name    string              `json:"name"`
	Headers map[string][]string `json:"headers"`
}

// adminPlugin is the part of a Kong plugin that the budget cases check.
type adminPlugin struct {
	Name   string `json:"name"`
	Config struct {
		Issuer string `json:"issuer"`
	} `json:"config"`
}

func adminBudgetRoutes(t *testing.T, gateway *Gateway) map[string]adminRoute {
	t.Helper()
	status, _, body := httpGet(gateway.AdminURL() + "/routes?size=1000")
	require.Equal(t, http.StatusOK, status, "admin GET /routes")

	var payload struct {
		Data []adminRoute `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &payload), "parsing admin /routes")

	routes := map[string]adminRoute{}
	for _, route := range payload.Data {
		// The well-known route is not an auth route and takes no strategy.
		if strings.HasPrefix(route.Name, "budget-status") && route.Name != "budget-status-well-known" {
			routes[route.Name] = route
		}
	}
	return routes
}

func adminRoutePlugins(t *testing.T, gateway *Gateway, route string) []adminPlugin {
	t.Helper()
	status, _, body := httpGet(gateway.AdminURL() + "/routes/" + route + "/plugins?size=1000")
	require.Equal(t, http.StatusOK, status, "admin GET /routes/%s/plugins", route)

	var payload struct {
		Data []adminPlugin `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &payload), "parsing plugins of route %s", route)
	return payload.Data
}

func pluginNames(plugins []adminPlugin) []string {
	names := make([]string, len(plugins))
	for i, p := range plugins {
		names[i] = p.Name
	}
	return names
}

// openidConnectIssuer returns the issuer of the route's one openid-connect
// plugin.
func openidConnectIssuer(t *testing.T, plugins []adminPlugin) string {
	t.Helper()
	var issuers []string
	for _, p := range plugins {
		if p.Name == "openid-connect" {
			issuers = append(issuers, p.Config.Issuer)
		}
	}
	require.Len(t, issuers, 1, "the route has one openid-connect plugin")
	return issuers[0]
}

// getWithHeaders performs a GET without following redirects.
func getWithHeaders(t *testing.T, url string, headers map[string]string) httpResponse {
	t.Helper()
	return httpGetNoRedirect(t, &http.Client{Timeout: 10 * time.Second}, url, headers)
}

// watchedIDP is an IdP mock paired with the name a failure message uses.
type watchedIDP struct {
	idp  *idpMock
	name string
}

// budgetRead is one read of a budget case. wants is the IdP whose strategy
// must validate the token, and quiet is the IdP that must not see a request.
type budgetRead struct {
	name       string
	headers    map[string]string
	wantStatus int
	wants      *watchedIDP
	quiet      *watchedIDP
}

// runBudgetReads performs each read and checks its status and the IdP that
// handled it.
func runBudgetReads(t *testing.T, proxyURL string, reads []budgetRead) {
	t.Helper()
	for _, read := range reads {
		read := read
		t.Run(read.name, func(t *testing.T) {
			// given
			quietHits := 0
			if read.quiet != nil {
				quietHits = read.quiet.idp.hitCount()
			}

			// when
			resp := getWithHeaders(t, proxyURL, read.headers)

			// then
			t.Logf("%s -> HTTP %d", read.name, resp.Status)
			require.Equal(t, read.wantStatus, resp.Status, "response body:\n%s", resp.Body)
			if read.wants != nil {
				require.True(t, idpFetchedJWKS(read.wants.idp),
					"%s saw no JWKS request, so its strategy did not run:\n%v",
					read.wants.name, read.wants.idp.hitPaths())
			}
			if read.quiet != nil {
				require.Equal(t, quietHits, read.quiet.idp.hitCount(),
					"%s handled a request from another route", read.quiet.name)
			}
		})
	}
}

// requireBudgetDocument checks the type and principal of a served read.
func requireBudgetDocument(t *testing.T, resp httpResponse) {
	t.Helper()
	require.Contains(t, resp.Header.Get("Content-Type"), "application/budget-status+json")
	require.Contains(t, resp.Body, `"principal":{"id":"principal/`+konnectPrincipalID+`"}`,
		"response body:\n%s", resp.Body)
}

// testBudgetStatusGivesEachAuthSetItsOwnRoute proves that two strategies with
// different headers get one route each. The image needs Konnect for the budget
// answer, so the reads assert the route and the auth stage, not the status.
func testBudgetStatusGivesEachAuthSetItsOwnRoute(t *testing.T, license string) {
	company := startIDPMock(t)
	subscription := startIDPMock(t)
	configPath := convertCase(t, "budget_status_auth_sets", "2.4",
		patchAll(patchIssuer(18091, company.Port), patchIssuer(18092, subscription.Port)))

	gateway := startGateway(t, GatewayOptions{
		Image:  gatewayImage(t, budgetStatusImage),
		Config: configPath,
		Env:    []string{licenseEnv(license)},
	})
	gateway.waitReady()
	proxyURL := gateway.ProxyURL() + budgetStatusProxyPath

	t.Run("two strategies with different headers: expect one route per set with its own plugins", func(t *testing.T) {
		// given
		routes := adminBudgetRoutes(t, gateway)

		// when
		shared, sharedOK := routes["budget-status"]
		header, headerOK := routes["budget-status-x-kong-id-token"]

		// then
		require.True(t, sharedOK, "no budget-status route: %v", routes)
		require.True(t, headerOK, "no budget-status-x-kong-id-token route: %v", routes)
		require.Empty(t, shared.Headers, "the shared route has a header rule")
		require.Equal(t, []string{"~*.+"}, header.Headers["x-kong-id-token"],
			"the header route matches on the header it reads")

		sharedPlugins := adminRoutePlugins(t, gateway, "budget-status")
		require.ElementsMatch(t, []string{"openid-connect", "key-auth", "ai-budget-status"},
			pluginNames(sharedPlugins), "the shared route plugins")
		require.Contains(t, openidConnectIssuer(t, sharedPlugins), fmt.Sprintf(":%d", company.Port),
			"the shared route uses the company IdP")

		headerPlugins := adminRoutePlugins(t, gateway, "budget-status-x-kong-id-token")
		require.ElementsMatch(t, []string{"openid-connect", "ai-budget-status"},
			pluginNames(headerPlugins), "the header route keeps no key-auth")
		require.Contains(t, openidConnectIssuer(t, headerPlugins), fmt.Sprintf(":%d", subscription.Port),
			"the header route uses the subscription IdP")
	})

	companyToken := idpToken(t, company, "ai-gateway", "ai-gateway.use")
	subscriptionToken := idpToken(t, subscription, "claude-code", "")
	require.NotEqual(t, company.URL, subscription.URL,
		"the subscription strategy uses a second identity provider")
	companyIDP := &watchedIDP{idp: company, name: "the company IdP"}
	subscriptionIDP := &watchedIDP{idp: subscription, name: "the subscription IdP"}

	runBudgetReads(t, proxyURL, []budgetRead{
		{
			name:       "a company token in Authorization: expect 503 from the budget plugin and the company IdP",
			headers:    map[string]string{"Authorization": bearer(companyToken)},
			wantStatus: konnectImageStatus, wants: companyIDP, quiet: subscriptionIDP,
		},
		{
			name:       "a company token with a static key: expect 503 and the company IdP",
			headers:    map[string]string{"Authorization": bearer(companyToken), "x-api-key": "e2e-static-key"},
			wantStatus: konnectImageStatus, wants: companyIDP, quiet: subscriptionIDP,
		},
		{
			name:       "a subscription token in x-kong-id-token: expect 503 and the subscription IdP",
			headers:    map[string]string{"x-kong-id-token": subscriptionToken},
			wantStatus: konnectImageStatus, wants: subscriptionIDP, quiet: companyIDP,
		},
		{
			name: "a subscription token with an Authorization header: expect 503 and the subscription IdP",
			headers: map[string]string{
				"x-kong-id-token": subscriptionToken, "Authorization": bearer(companyToken),
			},
			wantStatus: konnectImageStatus, wants: subscriptionIDP, quiet: companyIDP,
		},
		{
			name:       "a static key only: expect 503 without the subscription IdP",
			headers:    map[string]string{"x-api-key": "e2e-static-key"},
			wantStatus: konnectImageStatus, quiet: subscriptionIDP,
		},
		{
			name:       "a static key with an Authorization header: expect 503 and the company IdP",
			headers:    map[string]string{"x-api-key": "e2e-static-key", "Authorization": bearer(companyToken)},
			wantStatus: konnectImageStatus, wants: companyIDP, quiet: subscriptionIDP,
		},
		{
			name:       "a subscription token in Authorization only: expect 503 without the subscription IdP",
			headers:    map[string]string{"Authorization": bearer(subscriptionToken)},
			wantStatus: konnectImageStatus, quiet: subscriptionIDP,
		},
		{
			name:       "no credential: expect 503 without the subscription IdP",
			wantStatus: konnectImageStatus, quiet: subscriptionIDP,
		},
		{
			name:       "a bad header token: expect 503 without the company IdP",
			headers:    map[string]string{"x-kong-id-token": "not-a-jwt"},
			wantStatus: konnectImageStatus, quiet: companyIDP,
		},
		{
			name:       "a bad Authorization token: expect 503 without the subscription IdP",
			headers:    map[string]string{"Authorization": bearer("not-a-jwt")},
			wantStatus: konnectImageStatus, quiet: subscriptionIDP,
		},
		{
			name:       "an expired header token: expect 503 without the company IdP",
			headers:    map[string]string{"x-kong-id-token": idpExpiredToken(t, subscription, "claude-code")},
			wantStatus: konnectImageStatus, quiet: companyIDP,
		},
		{
			name:       "an expired Authorization token: expect 503 without the subscription IdP",
			headers:    map[string]string{"Authorization": bearer(idpExpiredToken(t, company, "ai-gateway"))},
			wantStatus: konnectImageStatus, quiet: subscriptionIDP,
		},
		{
			name:       "a subscription token from the second identity provider: expect 503 and the subscription IdP",
			headers:    map[string]string{"x-kong-id-token": subscriptionToken},
			wantStatus: konnectImageStatus, wants: subscriptionIDP, quiet: companyIDP,
		},
	})

	t.Run("a company read through the well-known route: expect 307 then 503 on the shared route", func(t *testing.T) {
		// given
		quietHits := subscription.hitCount()

		// when
		redirect := httpGetNoRedirect(t, &http.Client{Timeout: 10 * time.Second},
			gateway.ProxyURL()+wellKnownBudgetPath, nil)
		read := getWithHeaders(t, proxyURL, map[string]string{"Authorization": bearer(companyToken)})

		// then
		require.Equal(t, http.StatusTemporaryRedirect, redirect.Status)
		require.Equal(t, budgetStatusProxyPath, redirect.Location())
		require.Equal(t, konnectImageStatus, read.Status)
		require.True(t, idpFetchedJWKS(company), "the company IdP saw no JWKS request")
		require.Equal(t, quietHits, subscription.hitCount())
	})

	t.Run("a static key on the header route: expect only the openid-connect stage", func(t *testing.T) {
		// given
		companyHits := company.hitCount()

		// when
		withToken := getWithHeaders(t, proxyURL, map[string]string{
			"x-api-key": "e2e-static-key", "x-kong-id-token": subscriptionToken,
		})
		badToken := getWithHeaders(t, proxyURL, map[string]string{
			"x-api-key": "e2e-static-key", "x-kong-id-token": "not-a-jwt",
		})

		// then
		require.Equal(t, konnectImageStatus, withToken.Status)
		require.True(t, idpFetchedJWKS(subscription), "the subscription IdP saw no JWKS request")
		require.Equal(t, konnectImageStatus, badToken.Status)
		require.Equal(t, companyHits, company.hitCount(), "the request reached the company IdP")
	})
}

// testBudgetStatusKeepsTheFirstStrategyOnASharedHeader proves that the shared
// header route keeps only the first strategy. The dropped strategy's IdP never
// sees a request.
func testBudgetStatusKeepsTheFirstStrategyOnASharedHeader(t *testing.T, license string) {
	first := startIDPMock(t)
	second := startIDPMock(t)
	configPath := convertCase(t, "budget_status_same_header", "2.4",
		patchAll(patchIssuer(18091, first.Port), patchIssuer(18092, second.Port)))

	gateway := startGateway(t, GatewayOptions{
		Image:  gatewayImage(t, budgetStatusImage),
		Config: configPath,
		Env:    []string{licenseEnv(license)},
	})
	gateway.waitReady()
	proxyURL := gateway.ProxyURL() + budgetStatusProxyPath

	routes := adminBudgetRoutes(t, gateway)
	require.Len(t, routes, 1, "routes: %v", routes)
	route, ok := routes["budget-status-x-kong-id-token"]
	require.True(t, ok, "no budget-status-x-kong-id-token route: %v", routes)

	// given
	plugins := adminRoutePlugins(t, gateway, route.Name)

	// when
	firstRead := getWithHeaders(t, proxyURL, map[string]string{
		"x-kong-id-token": idpToken(t, first, "claude-code", ""),
	})

	// then
	require.Contains(t, openidConnectIssuer(t, plugins), fmt.Sprintf(":%d", first.Port),
		"the route uses the first strategy")
	require.Equal(t, konnectImageStatus, firstRead.Status)
	require.True(t, idpFetchedJWKS(first), "the first IdP saw no JWKS request")
	require.Zero(t, second.hitCount(), "the dropped strategy still ran: %v", second.hitPaths())
	getWithHeaders(t, proxyURL, map[string]string{"x-kong-id-token": idpToken(t, second, "claude-code", "")})
	require.Zero(t, second.hitCount(), "the dropped strategy still ran: %v", second.hitPaths())
}

// testBudgetStatusKeepsTheFirstStrategyOnTheDefaultHeader proves that the
// shared route keeps the first strategy when two read Authorization. The
// dropped strategy's IdP never sees a request.
func testBudgetStatusKeepsTheFirstStrategyOnTheDefaultHeader(t *testing.T, license string) {
	first := startIDPMock(t)
	second := startIDPMock(t)
	configPath := convertCase(t, "budget_status_same_default_header", "2.4",
		patchAll(patchIssuer(18091, first.Port), patchIssuer(18092, second.Port)))

	gateway := startGateway(t, GatewayOptions{
		Image:  gatewayImage(t, budgetStatusImage),
		Config: configPath,
		Env:    []string{licenseEnv(license)},
	})
	gateway.waitReady()
	proxyURL := gateway.ProxyURL() + budgetStatusProxyPath

	routes := adminBudgetRoutes(t, gateway)
	require.Contains(t, routes, "budget-status")

	// given
	plugins := adminRoutePlugins(t, gateway, "budget-status")

	// when
	firstRead := getWithHeaders(t, proxyURL, map[string]string{
		"Authorization": bearer(idpToken(t, first, "ai-gateway", "")),
	})

	// then
	require.Contains(t, openidConnectIssuer(t, plugins), fmt.Sprintf(":%d", first.Port),
		"the route uses the first strategy")
	require.Equal(t, konnectImageStatus, firstRead.Status)
	require.True(t, idpFetchedJWKS(first), "the first IdP saw no JWKS request")
	getWithHeaders(t, proxyURL, map[string]string{"Authorization": bearer(idpToken(t, second, "ai-gateway", ""))})
	require.Zero(t, second.hitCount(), "the dropped strategy still ran: %v", second.hitPaths())
}

// testBudgetStatusAnswers200ForValidCredentialsAnd401Otherwise proves the
// fixed output on a Konnect-mode data plane with a stub control plane and Kong
// Identity. A valid credential gets the budgets, and a missing or refused
// credential gets 401.
func testBudgetStatusAnswers200ForValidCredentialsAnd401Otherwise(t *testing.T, license string) {
	company := startIDPMock(t)
	subscription := startIDPMock(t)
	identity := startIdentityMock(t)
	cp := startBudgetCPMock(t)
	configPath := convertCase(t, "budget_status_konnect", "2.4",
		patchAll(patchIssuer(18091, company.Port), patchIssuer(18092, subscription.Port)))

	env := append([]string{licenseEnv(license)}, konnectEnv(cp, identity.URL)...)
	gateway := startGateway(t, GatewayOptions{
		Image:   gatewayImage(t, budgetStatusImage),
		Config:  configPath,
		Env:     env,
		RunArgs: konnectRunArgs(cp),
	})
	gateway.waitReadyProxy()
	proxyURL := gateway.ProxyURL() + budgetStatusProxyPath

	companyToken := idpToken(t, company, "ai-gateway", "ai-gateway.use")
	subscriptionToken := idpToken(t, subscription, "claude-code", "")
	require.NotEqual(t, company.URL, subscription.URL,
		"the subscription strategy uses a second identity provider")
	ok := http.StatusOK
	denied := http.StatusUnauthorized

	runBudgetReads(t, proxyURL, []budgetRead{
		{
			name:       "a company token in Authorization: expect 200",
			headers:    map[string]string{"Authorization": bearer(companyToken)},
			wantStatus: ok,
		},
		{
			name:       "a company token with a static key: expect 200",
			headers:    map[string]string{"Authorization": bearer(companyToken), "x-api-key": "e2e-static-key"},
			wantStatus: ok,
		},
		{
			name:       "a subscription token in x-kong-id-token: expect 200",
			headers:    map[string]string{"x-kong-id-token": subscriptionToken},
			wantStatus: ok,
		},
		{
			name: "a subscription token with an Authorization header: expect 200",
			headers: map[string]string{
				"x-kong-id-token": subscriptionToken, "Authorization": bearer(companyToken),
			},
			wantStatus: ok,
		},
		{
			name:       "a static key only: expect 200",
			headers:    map[string]string{"x-api-key": "e2e-static-key"},
			wantStatus: ok,
		},
		{
			name:       "a static key with an Authorization header: expect 200",
			headers:    map[string]string{"x-api-key": "e2e-static-key", "Authorization": bearer("not-a-jwt")},
			wantStatus: ok,
		},
		{
			name:       "a subscription token in Authorization only: expect 401",
			headers:    map[string]string{"Authorization": bearer(subscriptionToken)},
			wantStatus: denied,
		},
		{
			name:       "no credential: expect 401",
			wantStatus: denied,
		},
		{
			name:       "a bad header token: expect 401",
			headers:    map[string]string{"x-kong-id-token": "not-a-jwt"},
			wantStatus: denied,
		},
		{
			name:       "a bad Authorization token: expect 401",
			headers:    map[string]string{"Authorization": bearer("not-a-jwt")},
			wantStatus: denied,
		},
		{
			name:       "an expired header token: expect 401",
			headers:    map[string]string{"x-kong-id-token": idpExpiredToken(t, subscription, "claude-code")},
			wantStatus: denied,
		},
		{
			name:       "an expired Authorization token: expect 401",
			headers:    map[string]string{"Authorization": bearer(idpExpiredToken(t, company, "ai-gateway"))},
			wantStatus: denied,
		},
		{
			name:       "a subscription token from the second identity provider: expect 200",
			headers:    map[string]string{"x-kong-id-token": subscriptionToken},
			wantStatus: ok,
		},
	})

	t.Run("a company token: expect the budget document with its principal", func(t *testing.T) {
		// given
		headers := map[string]string{"Authorization": bearer(companyToken)}

		// when
		resp := getWithHeaders(t, proxyURL, headers)

		// then
		require.Equal(t, ok, resp.Status)
		requireBudgetDocument(t, resp)
	})

	t.Run("a company read through the well-known route: expect 307 then 200", func(t *testing.T) {
		// given
		headers := map[string]string{"Authorization": bearer(companyToken)}

		// when
		redirect := httpGetNoRedirect(t, &http.Client{Timeout: 10 * time.Second},
			gateway.ProxyURL()+wellKnownBudgetPath, nil)
		resp := getWithHeaders(t, proxyURL, headers)

		// then
		require.Equal(t, http.StatusTemporaryRedirect, redirect.Status)
		require.Equal(t, budgetStatusProxyPath, redirect.Location())
		require.Equal(t, ok, resp.Status)
	})

	t.Run("a static key on the header route: expect the openid-connect stage to decide", func(t *testing.T) {
		// given
		validToken := map[string]string{"x-api-key": "e2e-static-key", "x-kong-id-token": subscriptionToken}
		badToken := map[string]string{"x-api-key": "e2e-static-key", "x-kong-id-token": "not-a-jwt"}

		// when
		withToken := getWithHeaders(t, proxyURL, validToken)
		withoutToken := getWithHeaders(t, proxyURL, badToken)

		// then
		require.Equal(t, ok, withToken.Status, "a valid token authenticates on the header route")
		require.Equal(t, denied, withoutToken.Status, "the static key must not rescue a bad token")
	})

	t.Run("every served read: expect the control-plane query to name the principal", func(t *testing.T) {
		// given
		// The reads above ran against the same gateway.

		// when
		subjects := cp.querySubjects()

		// then
		require.NotEmpty(t, subjects, "the control plane saw no budget query")
		for _, subject := range subjects {
			require.Equal(t, "principal/"+konnectPrincipalID, subject)
		}
	})
}
