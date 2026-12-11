//go:build e2e

package e2e

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// e2eBearerToken is the AWS_BEARER_TOKEN_BEDROCK value of the gateway. Without
// it, the aws_iam provider calls the real AWS STS endpoint to check the
// credentials, and a test cannot mock that call. With it, the provider skips
// the check and sends the token as the Authorization header.
const e2eBearerToken = "e2e-bearer-token"

// testAgentHTTPUpstreamAWSAuth proves that ai-a2a-proxy applies the upstream
// auth of an http agent, and that an http agent without upstream auth stays a
// plain proxy.
func testAgentHTTPUpstreamAWSAuth(t *testing.T, license string) {
	upstream := startMockUpstream(t)

	configPath := convertCase(t, "agent_http_upstream_aws_auth", "2.1",
		patchAgentUpstreamPort(upstream.Port))

	gateway := startGateway(t, GatewayOptions{
		// TODO: update this to kong/kong-ai-gateway:2.4.0 once it is published.
		Image:  gatewayImage(t, "kong/kong-ai-gateway-dev:2.4.0-rc.2"),
		Config: configPath,
		Env:    []string{licenseEnv(license), "AWS_BEARER_TOKEN_BEDROCK=" + e2eBearerToken},
	})
	gateway.waitReady()

	const body = `{"prompt":"hello"}`
	headers := map[string]string{"Content-Type": "application/json"}

	resp := httpPost(t, gateway.ProxyURL()+"/agents/signed", headers, body)
	if resp.Status != http.StatusOK {
		t.Fatalf("signed agent: status %d, body %s\n%s", resp.Status, resp.Body, gateway.logs(50))
	}
	signed := hitWithPathSuffix(t, upstream, "/runtimes/signed/invocations")
	if want := "Bearer " + e2eBearerToken; signed.Authorization != want {
		t.Fatalf("signed agent: Authorization = %q, want %q", signed.Authorization, want)
	}

	resp = httpPost(t, gateway.ProxyURL()+"/agents/plain", headers, body)
	if resp.Status != http.StatusOK {
		t.Fatalf("plain agent: status %d, body %s\n%s", resp.Status, resp.Body, gateway.logs(50))
	}
	plain := hitWithPathSuffix(t, upstream, "/runtimes/plain/invocations")
	if plain.Authorization != "" {
		t.Fatalf("plain agent: the upstream request has Authorization = %q, want none", plain.Authorization)
	}
	t.Logf("PASS: the http agent with AWS auth gets the upstream auth and the plain http agent does not")
}

// hitWithPathSuffix returns the one request that the mock got for a path.
func hitWithPathSuffix(t *testing.T, m *mockUpstream, suffix string) recordedRequest {
	t.Helper()
	var found []recordedRequest
	for _, hit := range m.hits() {
		if strings.HasSuffix(strings.TrimRight(hit.Path, "/"), suffix) {
			found = append(found, hit)
		}
	}
	if len(found) != 1 {
		t.Fatalf("the mock got %d requests for %s, want 1: %+v", len(found), suffix, m.hits())
	}
	return found[0]
}

// patchAgentUpstreamPort sets the port of every agent URL.
func patchAgentUpstreamPort(port int) func([]byte) ([]byte, error) {
	return func(src []byte) ([]byte, error) {
		var doc yaml.Node
		if err := yaml.Unmarshal(src, &doc); err != nil {
			return nil, fmt.Errorf("parsing input.yaml: %w", err)
		}
		agents := mappingChild(&doc, "agents")
		if agents == nil || agents.Kind != yaml.SequenceNode || len(agents.Content) == 0 {
			return nil, errors.New("input.yaml has no agents list")
		}
		for _, agent := range agents.Content {
			cfg := mappingChild(agent, "config")
			url := mappingChild(cfg, "url")
			if url == nil {
				return nil, errors.New("an agent has no config.url")
			}
			setScalar(cfg, "url", strings.Replace(url.Value, "host.docker.internal:1/", fmt.Sprintf("host.docker.internal:%d/", port), 1))
		}
		return remarshal(&doc)
	}
}
