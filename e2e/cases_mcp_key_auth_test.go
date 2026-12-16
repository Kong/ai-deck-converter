//go:build e2e

package e2e

import (
	"strings"
	"testing"
)

// testMCPConversionListenerHidesKey proves that a conversion-listener tool
// call does not send the gateway key to the upstream.
func testMCPConversionListenerHidesKey(t *testing.T, license string) {
	rest := startMockUpstream(t)
	configPath := convertCase(t, "mcp_conversion_listener_hides_key", "2.4",
		patchMCPPort(18091, rest.Port))

	gateway := startGateway(t, GatewayOptions{
		Image:  gatewayImage(t, "kong/kong-ai-gateway-dev:latest"),
		Config: configPath,
		Env:    []string{licenseEnv(license)},
	})
	gateway.waitReady()

	const who = "reports: reports-client"
	url := gateway.ProxyURL() + "/mcp/reports"
	key := mcpHeaders("mcp-reports-secret", "")

	resp := httpPost(t, url, mcpHeaders("", ""), mcpInitializeBody(1))
	requireStatus(t, resp, 401, who+": request without a key")

	h := withSession(key, mcpOpenSession(t, url, key, who))
	before := len(rest.hits())
	resp = httpPost(t, url, h, toolsCallBody(3, "list-reports"))
	requireStatus(t, resp, 200, who+": tools/call list-reports")
	if !strings.Contains(resp.Body, "hello from the mock upstream") || strings.Contains(resp.Body, `"isError":true`) {
		t.Fatalf("%s: list-reports did not run against the mock upstream\nresponse body:\n%s", who, resp.Body)
	}
	requireNoGatewayKey(t, rest, before, who)
}

// requireNoGatewayKey requires that the upstream requests after index from
// carry no gateway key. A single-pass tool call keeps the client request.
// key-auth must stop the key at the gateway.
func requireNoGatewayKey(t *testing.T, upstream *mockUpstream, from int, who string) {
	t.Helper()
	hits := upstream.hits()
	if len(hits) <= from {
		t.Fatalf("%s: the tool call reached no upstream request", who)
	}
	for _, hit := range hits[from:] {
		if key := hit.ExtraHeaders["apikey"]; key != "" {
			t.Fatalf("%s: the upstream request %s carries the gateway key %q", who, hit.Path, key)
		}
	}
	t.Logf("PASS: %s: the tool call reaches the upstream without the gateway key", who)
}
