//go:build e2e

package e2e

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const (
	stargateClientKey = "Bearer sk-stargate-e2e"
	stargateContent   = "hello from the stargate mock"
)

const stargateChatAnswer = `{
  "id": "chatcmpl-1",
  "object": "chat.completion",
  "created": 1,
  "model": "stargate-fast",
  "choices": [
    {
      "index": 0,
      "message": {"role": "assistant", "content": "hello from the stargate mock"},
      "finish_reason": "stop"
    }
  ],
  "usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}
}`

// stargateResponsesAnswer has every field that the gateway decoder requires.
// It follows the kong-ee fixture
// spec/fixtures/ai-proxy/kfc-native/native/vercel/responses-response.json.
const stargateResponsesAnswer = `{
  "id": "resp-1",
  "object": "response",
  "created_at": 1,
  "status": "completed",
  "error": null,
  "incomplete_details": null,
  "instructions": null,
  "max_output_tokens": null,
  "model": "stargate-fast",
  "output": [
    {
      "id": "msg-1",
      "type": "message",
      "status": "completed",
      "role": "assistant",
      "content": [
        {"type": "output_text", "text": "hello from the stargate mock", "annotations": []}
      ]
    }
  ],
  "parallel_tool_calls": true,
  "previous_response_id": null,
  "reasoning": null,
  "store": false,
  "temperature": 1.0,
  "text": {"format": {"type": "text"}},
  "tool_choice": "none",
  "tools": [],
  "top_p": 1.0,
  "truncation": null,
  "usage": {
    "input_tokens": 1,
    "input_tokens_details": {"cached_tokens": 0, "cache_write_tokens": 0},
    "output_tokens": 1,
    "output_tokens_details": {"reasoning_tokens": 0},
    "total_tokens": 2
  },
  "user": null,
  "metadata": {}
}`

const stargateMessagesAnswer = `{
  "id": "msg-1",
  "type": "message",
  "role": "assistant",
  "model": "stargate-fast",
  "content": [{"type": "text", "text": "hello from the stargate mock"}],
  "stop_reason": "end_turn",
  "usage": {"input_tokens": 1, "output_tokens": 1}
}`

// startStargateMock answers each Stargate operation in its own wire format.
func startStargateMock(t *testing.T) *mockUpstream {
	t.Helper()
	m := &mockUpstream{t: t}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		m.record(recordedRequest{
			Path:          r.URL.Path,
			Query:         r.URL.RawQuery,
			Authorization: r.Header.Get("Authorization"),
			ExtraHeaders: map[string]string{
				"x-api-key": r.Header.Get("x-api-key"),
			},
			Body: string(body),
		})

		var answer string
		switch r.URL.Path {
		case "/v1/chat/completions":
			answer = stargateChatAnswer
		case "/v1/responses":
			answer = stargateResponsesAnswer
		case "/v1/messages":
			answer = stargateMessagesAnswer
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"the stargate mock does not serve this path"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, answer)
	})
	m.Port = serveOnFreePort(t, mux)
	m.URL = fmt.Sprintf("http://host.docker.internal:%d", m.Port)
	return m
}

// patchUpstreamBaseURL sets upstream_base_url on each model target.
// The data plane then builds the Stargate operation path on the mock host.
func patchUpstreamBaseURL(port int) func([]byte) ([]byte, error) {
	return func(src []byte) ([]byte, error) {
		var doc yaml.Node
		if err := yaml.Unmarshal(src, &doc); err != nil {
			return nil, fmt.Errorf("parsing input.yaml: %w", err)
		}
		models := mappingChild(&doc, "models")
		if models == nil || models.Kind != yaml.SequenceNode {
			return nil, errors.New("input.yaml has no models list")
		}
		upstream := fmt.Sprintf("http://host.docker.internal:%d", port)
		for _, model := range models.Content {
			targets := mappingChild(model, "targets")
			if targets == nil || targets.Kind != yaml.SequenceNode {
				continue
			}
			for _, target := range targets.Content {
				setScalar(mappingChild(target, "config"), "upstream_base_url", upstream)
			}
		}
		return remarshal(&doc)
	}
}

// testKongStargateProvider proves that a 2.5 data plane loads a kong-stargate
// model and sends each format to its Stargate operation path. Stargate uses
// managed authentication, so the client key reaches the upstream unchanged.
func testKongStargateProvider(t *testing.T, license string) {
	mock := startStargateMock(t)
	configPath := convertCase(t, "kong_stargate_provider", "2.5", patchUpstreamBaseURL(mock.Port))

	// The kong_stargate provider is on aigw-master only until 2.5 ships.
	gateway := startGateway(t, GatewayOptions{
		Image:  gatewayImage(t, "kong/kong-ai-gateway-dev:aigw-master"),
		Config: configPath,
		Env:    []string{licenseEnv(license)},
	})
	gateway.waitReady()

	t.Run("routes loaded", func(t *testing.T) {
		requireRoutesLoaded(t, gateway,
			"openai-chat", "openai-responses", "anthropic-messages",
			"openai-models-stargate", "anthropic-models-stargate")
	})

	operations := []struct {
		name, path, upstreamPath, body string
	}{
		{
			name:         "openai chat",
			path:         "/stargate/chat/completions",
			upstreamPath: "/v1/chat/completions",
			body:         `{"model":"stargate-fast","messages":[{"role":"user","content":"hi"}]}`,
		},
		{
			name:         "openai responses",
			path:         "/stargate/responses",
			upstreamPath: "/v1/responses",
			body:         `{"model":"stargate-fast","input":"hi"}`,
		},
		{
			name:         "anthropic messages",
			path:         "/stargate/v1/messages",
			upstreamPath: "/v1/messages",
			body: `{"model":"stargate-fast","max_tokens":16,` +
				`"messages":[{"role":"user","content":"hi"}]}`,
		},
	}
	for _, op := range operations {
		t.Run(op.name, func(t *testing.T) {
			before := len(mock.hits())
			resp := httpPost(t, gateway.ProxyURL()+op.path, map[string]string{
				"Content-Type":      "application/json",
				"Authorization":     stargateClientKey,
				"anthropic-version": "2023-06-01",
			}, op.body)
			requireStatus(t, resp, 200, op.name)
			if !strings.Contains(resp.Body, stargateContent) {
				t.Fatalf("%s: response did not come from the stargate mock:\n%s", op.name, resp.Body)
			}

			hits := mock.hits()[before:]
			if len(hits) != 1 {
				t.Fatalf("%s: expected 1 request at the stargate mock, saw %d", op.name, len(hits))
			}
			hit := hits[0]
			if hit.Path != op.upstreamPath {
				t.Fatalf("%s: mock request path is %q, want %q", op.name, hit.Path, op.upstreamPath)
			}
			if hit.Authorization != stargateClientKey {
				t.Fatalf("%s: mock request carried Authorization %q, want the client key %q",
					op.name, hit.Authorization, stargateClientKey)
			}
			if hit.ExtraHeaders["x-api-key"] != "" {
				t.Fatalf("%s: the gateway added x-api-key %q", op.name, hit.ExtraHeaders["x-api-key"])
			}
			if !strings.Contains(hit.Body, `"stargate-fast"`) {
				t.Fatalf("%s: mock request body does not carry the plain model name:\n%s", op.name, hit.Body)
			}
		})
	}

	t.Run("gateway adds no credential", func(t *testing.T) {
		before := len(mock.hits())
		resp := httpPost(t, gateway.ProxyURL()+"/stargate/chat/completions",
			map[string]string{"Content-Type": "application/json"},
			`{"model":"stargate-fast","messages":[{"role":"user","content":"hi"}]}`)
		requireStatus(t, resp, 200, "request without a client key")
		hits := mock.hits()[before:]
		if len(hits) != 1 {
			t.Fatalf("expected 1 request at the stargate mock, saw %d", len(hits))
		}
		if hits[0].Authorization != "" {
			t.Fatalf("the gateway added Authorization %q", hits[0].Authorization)
		}
	})

	// ai-models-list picks the list format from the anthropic-version header.
	// The route path does not select it.
	for _, list := range []struct {
		name, path string
		headers    map[string]string
	}{
		{"openai model list", "/stargate/models", nil},
		{"anthropic model list", "/stargate/v1/models", map[string]string{"anthropic-version": "2023-06-01"}},
	} {
		t.Run(list.name, func(t *testing.T) {
			resp := httpDo(t, http.MethodGet, gateway.ProxyURL()+list.path, list.headers, "")
			requireStatus(t, resp, 200, list.name)
			if !strings.Contains(resp.Body, `"stargate-fast"`) {
				t.Fatalf("%s does not list stargate-fast:\n%s", list.name, resp.Body)
			}
		})
	}
}
