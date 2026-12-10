//go:build e2e

package e2e

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/Kong/ai-deck-converter/internal/aimap"
)

const mockAuthHeaderValue = "Bearer e2e-mock-secret"

// testSingleModelMultipleAliases proves each alias of a body-selector model
// routes through its own ai-proxy-advanced copy to the (mocked) OpenAI
// upstream with the provider credential applied. The converter emits one
// ai-proxy-advanced plugin and ai_models entry per alias, joined by the
// ai-gateway-model-alias-group tag.
func testSingleModelMultipleAliases(t *testing.T, license string) {
	mock := startMockUpstream(t)
	configPath := convertCase(t, "single_model_multiple_aliases", "2.0", patchMockUpstream(mock.Port, mockAuthHeaderValue))

	gateway := startGateway(t, GatewayOptions{
		Image:  gatewayImage(t, "kong/kong-ai-gateway:2.0.2"),
		Config: configPath,
		Env:    []string{licenseEnv(license)},
	})
	gateway.waitReady()

	for _, alias := range []string{"my-body-alias-value", "my-second-alias-value"} {
		t.Run("alias="+alias, func(t *testing.T) {
			resp := httpPost(t, gateway.ProxyURL()+"/ai-body-alias/chat/completions",
				map[string]string{"Content-Type": "application/json"},
				fmt.Sprintf(`{"my-model-alias": %q, "messages": [{"role": "user", "content": "Say hello in one word."}]}`, alias))

			requireStatus(t, resp, 200, fmt.Sprintf("alias %q", alias))
			if !strings.Contains(resp.Body, "hello from the mock upstream") {
				t.Fatalf("alias %q: response did not come from the mock upstream:\n%s", alias, resp.Body)
			}
			if via := headerValue(resp.Header, "Via"); !strings.Contains(strings.ToLower(via), "kong") {
				t.Fatalf("alias %q: no 'Via: ... kong' header: the response did not come through the gateway", alias)
			}
			t.Logf("PASS: alias %q proxied through the gateway to the mock upstream", alias)
		})
	}

	hits := mock.hits()
	if len(hits) < 2 {
		t.Fatalf("expected both aliases to reach the mock upstream, saw %d request(s)", len(hits))
	}
	for i, hit := range hits {
		if !strings.Contains(hit.Body, `"gpt-5.2"`) {
			t.Fatalf("mock request %d body does not carry the target model name gpt-5.2:\n%s", i+1, hit.Body)
		}
		if hit.Authorization != mockAuthHeaderValue {
			t.Fatalf("mock request %d carried Authorization %q, want %q (the provider credential must be applied to every alias)",
				i+1, hit.Authorization, mockAuthHeaderValue)
		}
	}
	t.Logf("PASS: all %d alias requests carried the provider credential to the mock upstream", len(hits))
}

// testPreFunctionModelPolicyRunsAfterModelSelection proves that a model
// policy whose priority outranks ai-model-selector still runs for its model.
// The route's ai-model-selector carries the ordering Kong reads before the
// model is known. A model-scoped plugin's own ordering is never read.
func testPreFunctionModelPolicyRunsAfterModelSelection(t *testing.T, license string) {
	mock := startMockUpstream(t)
	configPath := convertCase(t, "pre_function_model_ordering", "2.0", patchMockUpstream(mock.Port, mockAuthHeaderValue))

	gateway := startGateway(t, GatewayOptions{
		Image:  gatewayImage(t, "kong/kong-ai-gateway:2.0.2"),
		Config: configPath,
		Env:    []string{licenseEnv(license)},
	})
	gateway.waitReady()

	chat := func(t *testing.T, alias string) httpResponse {
		t.Helper()
		return httpPost(t, gateway.ProxyURL()+"/ai-ordering-probe/chat/completions",
			map[string]string{"Content-Type": "application/json"},
			fmt.Sprintf(`{"model": %q, "messages": [{"role": "user", "content": "hi"}]}`, alias))
	}

	for _, alias := range []string{"ordering-probe-alias-one", "ordering-probe-alias-two"} {
		t.Run("guarded alias="+alias, func(t *testing.T) {
			resp := chat(t, alias)
			requireStatus(t, resp, 200, fmt.Sprintf("alias %q", alias))
			var probe struct {
				SelectedModel *string `json:"selected_model"`
			}
			if err := json.Unmarshal([]byte(resp.Body), &probe); err != nil || probe.SelectedModel == nil {
				t.Fatalf("alias %q: expected the probe's selected_model JSON, got:\n%s", alias, resp.Body)
			}
			if *probe.SelectedModel != alias {
				t.Fatalf("alias %q: probe saw ngx.ctx.ai_model %q, want %q", alias, *probe.SelectedModel, alias)
			}
			t.Logf("PASS: alias %q ran the model-scoped pre-function after model selection", alias)
		})
	}

	if hits := mock.hits(); len(hits) != 0 {
		t.Fatalf("guarded aliases must not reach the mock upstream, saw %d request(s)", len(hits))
	}

	t.Run("unguarded alias=unguarded-alias", func(t *testing.T) {
		resp := chat(t, "unguarded-alias")
		requireStatus(t, resp, 200, `alias "unguarded-alias"`)
		if !strings.Contains(resp.Body, "hello from the mock upstream") {
			t.Fatalf("unguarded alias: expected the mock upstream's response (the probe is scoped to the other model), got:\n%s",
				resp.Body)
		}
		t.Logf("PASS: the model-scoped pre-function did not run for a model without the policy")
	})
}

// testPreFunctionModelOrderingKeepsAuthFirst proves that reordering keeps
// authentication ahead of ai-model-selector and the model policy. An
// unauthenticated request gets the 401 and never reaches the pre-function.
func testPreFunctionModelOrderingKeepsAuthFirst(t *testing.T, license string) {
	mock := startMockUpstream(t)
	configPath := convertCase(t, "pre_function_model_ordering_auth", "2.0", patchMockUpstream(mock.Port, mockAuthHeaderValue))

	gateway := startGateway(t, GatewayOptions{
		Image:  gatewayImage(t, "kong/kong-ai-gateway:2.0.2"),
		Config: configPath,
		Env:    []string{licenseEnv(license)},
	})
	gateway.waitReady()

	chat := func(t *testing.T, apiKey string) httpResponse {
		t.Helper()
		headers := map[string]string{"Content-Type": "application/json"}
		if apiKey != "" {
			headers["x-api-key"] = apiKey
		}
		return httpPost(t, gateway.ProxyURL()+"/ai-auth-ordering-probe/chat/completions", headers,
			`{"model": "auth-ordering-probe-alias", "messages": [{"role": "user", "content": "hi"}]}`)
	}

	for name, apiKey := range map[string]string{"no key": "", "wrong key": "not-the-key"} {
		t.Run("unauthenticated "+name, func(t *testing.T) {
			resp := chat(t, apiKey)
			requireStatus(t, resp, 401, name)
			if strings.Contains(resp.Body, "selected_model") {
				t.Fatalf("%s: the model-scoped pre-function ran before authentication rejected the request:\n%s",
					name, resp.Body)
			}
			t.Logf("PASS: %s was rejected before the model-scoped pre-function ran", name)
		})
	}

	t.Run("authenticated", func(t *testing.T) {
		resp := chat(t, "ordering-probe-secret")
		requireStatus(t, resp, 200, "valid key")
		var probe struct {
			SelectedModel *string `json:"selected_model"`
		}
		if err := json.Unmarshal([]byte(resp.Body), &probe); err != nil || probe.SelectedModel == nil {
			t.Fatalf("valid key: expected the probe's selected_model JSON, got:\n%s", resp.Body)
		}
		if *probe.SelectedModel != "auth-ordering-probe-alias" {
			t.Fatalf("valid key: probe saw ngx.ctx.ai_model %q, want %q", *probe.SelectedModel, "auth-ordering-probe-alias")
		}
		t.Logf("PASS: an authenticated request ran the model-scoped pre-function after model selection")
	})

	if hits := mock.hits(); len(hits) != 0 {
		t.Fatalf("no request must reach the mock upstream, saw %d request(s)", len(hits))
	}
}

// testModelScopedRequestTermination proves that a model-scoped
// request-termination policy runs on a route whose selector has an ordering.
// The route has one auth strategy, so key-auth rejects the request itself.
// request-termination then stays out of the ordering and runs after the model
// is known.
func testModelScopedRequestTermination(t *testing.T, license string) {
	mock := startMockUpstream(t)
	configPath := convertCase(t, "model_scoped_request_termination_auth", "2.0",
		patchMockUpstream(mock.Port, mockAuthHeaderValue))

	gateway := startGateway(t, GatewayOptions{
		Image:  gatewayImage(t, "kong/kong-ai-gateway:2.0.2"),
		Config: configPath,
		Env:    []string{licenseEnv(license)},
	})
	gateway.waitReady()

	chat := func(t *testing.T, apiKey, alias string) httpResponse {
		t.Helper()
		headers := map[string]string{"Content-Type": "application/json"}
		if apiKey != "" {
			headers["x-api-key"] = apiKey
		}
		return httpPost(t, gateway.ProxyURL()+"/ai-termination-probe/chat/completions", headers,
			fmt.Sprintf(`{"model": %q, "messages": [{"role": "user", "content": "hi"}]}`, alias))
	}

	for name, apiKey := range map[string]string{"no key": "", "wrong key": "not-the-key"} {
		for _, alias := range []string{"probed-alias", "blocked-alias", "open-alias"} {
			t.Run("unauthenticated "+name+" alias="+alias, func(t *testing.T) {
				resp := chat(t, apiKey, alias)
				requireStatus(t, resp, 401, name)
				if strings.Contains(resp.Body, "selected_model") || strings.Contains(resp.Body, "model blocked") {
					t.Fatalf("%s: a model-scoped policy ran before key-auth rejected the request:\n%s", name, resp.Body)
				}
				t.Logf("PASS: %s was rejected by key-auth before any model-scoped policy ran", name)
			})
		}
	}

	t.Run("authenticated alias=blocked-alias", func(t *testing.T) {
		resp := chat(t, "termination-probe-secret", "blocked-alias")
		requireStatus(t, resp, 403, "blocked alias")
		if !strings.Contains(resp.Body, "model blocked") {
			t.Fatalf("blocked alias: expected the request-termination message, got:\n%s", resp.Body)
		}
		t.Logf("PASS: the model-scoped request-termination ran after model selection")
	})

	t.Run("authenticated alias=probed-alias", func(t *testing.T) {
		resp := chat(t, "termination-probe-secret", "probed-alias")
		requireStatus(t, resp, 200, "probed alias")
		var probe struct {
			SelectedModel *string `json:"selected_model"`
		}
		if err := json.Unmarshal([]byte(resp.Body), &probe); err != nil || probe.SelectedModel == nil {
			t.Fatalf("probed alias: expected the probe's selected_model JSON, got:\n%s", resp.Body)
		}
		if *probe.SelectedModel != "probed-alias" {
			t.Fatalf("probed alias: probe saw ngx.ctx.ai_model %q, want %q", *probe.SelectedModel, "probed-alias")
		}
		t.Logf("PASS: the model-scoped pre-function still ran after model selection")
	})

	t.Run("authenticated alias=open-alias", func(t *testing.T) {
		resp := chat(t, "termination-probe-secret", "open-alias")
		requireStatus(t, resp, 200, "open alias")
		if !strings.Contains(resp.Body, "hello from the mock upstream") {
			t.Fatalf("open alias: expected the mock upstream's response, got:\n%s", resp.Body)
		}
		t.Logf("PASS: a model without policies on the same route reached the upstream")
	})

	if hits := mock.hits(); len(hits) != 1 {
		t.Fatalf("only the open alias must reach the mock upstream, saw %d request(s)", len(hits))
	}
}

// testGeminiModelAllCapabilities proves the data plane accepts a gemini model
// declaring every capability the gemini section serves, which renders on both
// the Gemini Standard API and the Gemini Enterprise AI paths. A DB-less gateway refuses to start on
// a declarative config it rejects, so readiness alone shows acceptance; the
// admin API check then confirms every route was actually loaded.
func testGeminiModelAllCapabilities(t *testing.T, license string) {
	configPath := convertCase(t, "gemini_model_all_capabilities", "2.0", nil)

	gateway := startGateway(t, GatewayOptions{
		Image:  gatewayImage(t, "kong/kong-ai-gateway:2.0.2"),
		Config: configPath,
		Env:    []string{licenseEnv(license)},
	})
	gateway.waitReady()

	loaded := requireRoutesLoaded(t, gateway,
		"gemini-generate", "gemini-enterprise-generate",
		"gemini-embeddings", "gemini-enterprise-embeddings",
		"gemini-predict", "gemini-predict-long-running",
		"gemini-ranking",
		"gemini-batches", "gemini-enterprise-batches",
		"gemini-files",
	)
	t.Logf("PASS: the gateway accepted all %d gemini capability routes", loaded)
}

// testGeminiInteractionsAPI proves the data plane accepts gemini targets on
// llm/v1/responses in the gemini format.
func testGeminiInteractionsAPI(t *testing.T, license string) {
	configPath := convertCase(t, "gemini_interactions_api", "2.3", nil)

	gateway := startGateway(t, GatewayOptions{
		Image:  gatewayImage(t, "kong/kong-ai-gateway:2.3.0"),
		Config: configPath,
		Env:    []string{licenseEnv(license)},
	})
	gateway.waitReady()

	loaded := requireRoutesLoaded(t, gateway,
		"gemini-responses", "gemini-beta-responses",
		"gemini-enterprise-responses", "gemini-enterprise-beta-responses",
	)
	t.Logf("PASS: the gateway accepted all %d gemini interactions routes", loaded)
}

// testBedrockModelAllEndpoints proves the data plane accepts every bedrock
// endpoint and every bedrock mantle endpoint. A mantle target serves only the
// openai chat, responses, and files endpoints and the anthropic messages
// endpoint.
func testBedrockModelAllEndpoints(t *testing.T, license string) {
	configPath := convertCase(t, "bedrock_model_all_endpoints", "2.3", nil)

	gateway := startGateway(t, GatewayOptions{
		Image:  gatewayImage(t, "kong/kong-ai-gateway:2.3.0"),
		Config: configPath,
		Env:    []string{licenseEnv(license)},
	})
	gateway.waitReady()

	loaded := requireRoutesLoaded(t, gateway,
		"bedrock-converse", "bedrock-invoke", "bedrock-chat", "bedrock-messages",
		"bedrock-retrieve", "bedrock-rerank",
		"bedrock-invoke-2", "bedrock-invoke-3", "bedrock-async-invoke",
		"bedrock-async-invoke-lifecycle", "bedrock-batches",
		"openai-chat", "openai-responses", "anthropic-messages", "openai-files",
	)
	t.Logf("PASS: the gateway accepted all %d bedrock and bedrock mantle routes", loaded)
}

// testBedrockMantleVPCEndpoint proves the data plane accepts a bedrock target
// that sets endpoint_type mantle and vpc_endpoint together. The admin API
// check confirms that the loaded targets keep both fields.
func testBedrockMantleVPCEndpoint(t *testing.T, license string) {
	configPath := convertCase(t, "bedrock_mantle_vpc_endpoint", "2.3", nil)

	gateway := startGateway(t, GatewayOptions{
		Image:  gatewayImage(t, "kong/kong-ai-gateway:2.3.0"),
		Config: configPath,
		Env:    []string{licenseEnv(license)},
	})
	gateway.waitReady()

	loaded := requireRoutesLoaded(t, gateway, "openai-chat", "openai-responses", "anthropic-messages", "openai-files")

	status, _, body := httpGet(gateway.AdminURL() + "/plugins?size=1000")
	if status != 200 {
		t.Fatalf("GET /plugins returned %d:\n%s", status, body)
	}
	var plugins struct {
		Data []struct {
			Name   string `json:"name"`
			Config struct {
				Targets []struct {
					Model struct {
						Options struct {
							Bedrock struct {
								EndpointType string `json:"endpoint_type"`
								VPCEndpoint  string `json:"vpc_endpoint"`
							} `json:"bedrock"`
						} `json:"options"`
					} `json:"model"`
				} `json:"targets"`
			} `json:"config"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &plugins); err != nil {
		t.Fatalf("decoding GET /plugins: %v\n%s", err, body)
	}
	targets := 0
	for _, p := range plugins.Data {
		if p.Name != "ai-proxy-advanced" {
			continue
		}
		for _, target := range p.Config.Targets {
			bedrock := target.Model.Options.Bedrock
			if bedrock.EndpointType != "mantle" || bedrock.VPCEndpoint == "" {
				t.Fatalf("loaded target has endpoint_type %q and vpc_endpoint %q, want mantle and a VPC endpoint",
					bedrock.EndpointType, bedrock.VPCEndpoint)
			}
			targets++
		}
	}
	if targets == 0 {
		t.Fatalf("the gateway loaded no ai-proxy-advanced targets:\n%s", body)
	}
	t.Logf("PASS: the gateway accepted %d routes and %d mantle targets with a vpc_endpoint", loaded, targets)
}

// testModelResponseTransformerOrdering proves a model-scoped response
// transformer still changes the response body. ai-proxy-advanced writes the
// body in body_filter at a lower priority than the transformer's 800, so
// without a clone the transformer's body change is overwritten and only the
// header change survives. The converter emits a clone below ai-proxy-advanced,
// which keeps both changes.
func testModelResponseTransformerOrdering(t *testing.T, license string) {
	mock := startMockUpstream(t)
	configPath := convertCase(t, "model_response_transformer_ordering", "2.3", patchMockUpstream(mock.Port, mockAuthHeaderValue))

	gateway := startGateway(t, GatewayOptions{
		Image:  gatewayImage(t, "kong/kong-ai-gateway:2.3.0"),
		Config: configPath,
		Env:    []string{licenseEnv(license)},
	})
	gateway.waitReady()

	requireRoutesLoaded(t, gateway, "openai-chat")

	// Both transformers must be cloned below ai-proxy-advanced, or the data
	// plane ignores the body change the case asserts.
	status, _, body := httpGet(gateway.AdminURL() + "/cloned-plugins")
	if status != 200 {
		t.Fatalf("GET /cloned-plugins returned %d:\n%s", status, body)
	}
	var cloned struct {
		Data []struct {
			Ref      string `json:"ref"`
			Priority int    `json:"priority"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &cloned); err != nil {
		t.Fatalf("decoding GET /cloned-plugins: %v\n%s", err, body)
	}
	priorities := map[string]int{}
	for _, c := range cloned.Data {
		priorities[c.Ref] = c.Priority
	}
	for _, ref := range []string{"response-transformer", "response-transformer-advanced"} {
		priority := priorities[ref]
		if aiProxyPriority := aimap.PluginPriority["ai-proxy-advanced"]; priority == 0 || priority >= aiProxyPriority {
			t.Fatalf("the gateway did not load a %s clone below ai-proxy-advanced (%d); cloned plugins:\n%s",
				ref, aiProxyPriority, body)
		}
	}

	chat := func(t *testing.T, alias, acceptEncoding string) httpResponse {
		t.Helper()
		return httpPost(t, gateway.ProxyURL()+"/ai-response-transform/chat/completions",
			map[string]string{"Content-Type": "application/json", "Accept-Encoding": acceptEncoding},
			fmt.Sprintf(`{"model": %q, "messages": [{"role": "user", "content": "hi"}]}`, alias))
	}

	t.Run("advanced transformer, no compression", func(t *testing.T) {
		resp := chat(t, "advanced-transformed-alias", "identity")
		requireStatus(t, resp, 200, "advanced transformer response")
		if got := headerValue(resp.Header, "X-Added"); got != "av" {
			t.Fatalf("the header transform did not apply: X-Added is %q, want \"av\"", got)
		}
		jsonBody := decodeJSONBody(t, resp.Body, "identity")
		if _, ok := jsonBody["object"]; ok {
			t.Fatalf("the body transform did not apply: the removed property \"object\" is still present:\n%s", resp.Body)
		}
		if got := jsonBody["added"]; got != "yes" {
			t.Fatalf("the body transform did not apply: added is %v, want \"yes\"", got)
		}
		t.Logf("PASS: the advanced transformer changed both the header and the body")
	})

	// ai-proxy-advanced gzips the response for a client that accepts gzip. The
	// advanced plugin inflates and deflates it, so its body change still lands.
	t.Run("advanced transformer, gzip", func(t *testing.T) {
		resp := chat(t, "advanced-transformed-alias", "gzip")
		requireStatus(t, resp, 200, "advanced transformer gzip response")
		payload := gunzipBody(t, resp)
		if got := headerValue(resp.Header, "X-Added"); got != "av" {
			t.Fatalf("the header transform did not apply: X-Added is %q, want \"av\"", got)
		}
		jsonBody := decodeJSONBody(t, payload, "gzip")
		if _, ok := jsonBody["object"]; ok {
			t.Fatalf("the body transform did not apply over gzip: the removed property \"object\" is still present:\n%s", payload)
		}
		if got := jsonBody["added"]; got != "yes" {
			t.Fatalf("the body transform did not apply over gzip: added is %v, want \"yes\"", got)
		}
		t.Logf("PASS: the advanced transformer changed both the header and the body over gzip")
	})

	t.Run("plain transformer, no compression", func(t *testing.T) {
		resp := chat(t, "plain-transformed-alias", "identity")
		requireStatus(t, resp, 200, "plain transformer response")
		if got := headerValue(resp.Header, "X-Plain"); got != "av" {
			t.Fatalf("the header transform did not apply: X-Plain is %q, want \"av\"", got)
		}
		jsonBody := decodeJSONBody(t, resp.Body, "identity")
		if got := jsonBody["plain"]; got != "yes" {
			t.Fatalf("the body transform did not apply: plain is %v, want \"yes\"", got)
		}
		t.Logf("PASS: the plain transformer changed both the header and the body")
	})

	// Pins the documented limit: response-transformer does not decode the gzip
	// body, so only the header change reaches a gzip-accepting client.
	t.Run("plain transformer, gzip limitation", func(t *testing.T) {
		resp := chat(t, "plain-transformed-alias", "gzip")
		requireStatus(t, resp, 200, "plain transformer gzip response")
		if got := headerValue(resp.Header, "X-Plain"); got != "av" {
			t.Fatalf("the header transform did not apply: X-Plain is %q, want \"av\"", got)
		}
		payload := gunzipBody(t, resp)
		jsonBody := decodeJSONBody(t, payload, "gzip")
		if _, ok := jsonBody["plain"]; ok {
			t.Fatalf("the plain transformer unexpectedly changed a gzip body; update the documented limit:\n%s", payload)
		}
		t.Logf("PASS: the plain transformer's gzip limit matches the converter's warning")
	})

	if hits := mock.hits(); len(hits) == 0 {
		t.Fatal("the request never reached the mock upstream")
	}
}

// decodeJSONBody decodes body, which fails the test with context on error.
func decodeJSONBody(t *testing.T, body, label string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("%s: the response body is not JSON: %v\n%s", label, err, body)
	}
	return out
}

// gunzipBody returns the decompressed body of a gzip-encoded response. The
// request sets Accept-Encoding explicitly, so the Go transport passes the
// bytes through and the Content-Encoding header is visible.
func gunzipBody(t *testing.T, resp httpResponse) string {
	t.Helper()
	if got := headerValue(resp.Header, "Content-Encoding"); got != "gzip" {
		t.Fatalf("the gateway did not gzip the response: Content-Encoding is %q", got)
	}
	reader, err := gzip.NewReader(strings.NewReader(resp.Body))
	if err != nil {
		t.Fatalf("opening the gzip response body: %v", err)
	}
	defer reader.Close()
	payload, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("reading the gzip response body: %v", err)
	}
	return string(payload)
}

// requireRoutesLoaded fails t unless the gateway loaded each route in names.
// It returns the count of loaded routes.
func requireRoutesLoaded(t *testing.T, gateway *Gateway, names ...string) int {
	t.Helper()
	status, _, body := httpGet(gateway.AdminURL() + "/routes")
	if status != 200 {
		t.Fatalf("GET /routes returned %d:\n%s", status, body)
	}
	var routes struct {
		Data []struct {
			Name string `json:"name"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &routes); err != nil {
		t.Fatalf("decoding GET /routes: %v\n%s", err, body)
	}
	loaded := map[string]bool{}
	for _, r := range routes.Data {
		loaded[r.Name] = true
	}
	for _, name := range names {
		if !loaded[name] {
			t.Fatalf("route %q was not loaded by the gateway; loaded routes: %v", name, loaded)
		}
	}
	return len(routes.Data)
}

// testRouteModels proves that two models on one Route each get
// requests by their model name. The converter lowers the Route to one Kong
// route with one ai-model-selector.
func testRouteModels(t *testing.T, license string) {
	mock := startMockUpstream(t)
	configPath := convertCase(t, "route_models", "2.4", patchMockUpstream(mock.Port, mockAuthHeaderValue))

	gateway := startGateway(t, GatewayOptions{
		Image:  gatewayImage(t, "kong/kong-ai-gateway-dev:aigw-master"),
		Config: configPath,
		Env:    []string{licenseEnv(license)},
	})
	gateway.waitReady()

	for _, model := range []string{"shared-one", "shared-two"} {
		t.Run("model="+model, func(t *testing.T) {
			resp := httpPost(t, gateway.ProxyURL()+"/ai-shared/chat/completions",
				map[string]string{"Content-Type": "application/json"},
				fmt.Sprintf(`{"model": %q, "messages": [{"role": "user", "content": "hi"}]}`, model))
			requireStatus(t, resp, 200, fmt.Sprintf("model %q", model))
			if !strings.Contains(resp.Body, "hello from the mock upstream") {
				t.Fatalf("model %q: response did not come from the mock upstream:\n%s", model, resp.Body)
			}
		})
	}
}
