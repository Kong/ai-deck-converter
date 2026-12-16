package aimap

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFormats(t *testing.T) {
	got := Formats()
	// The valid Format.Type values: EndpointTable sections plus passthrough, which is a format
	// without a section of its own.
	want := []string{"anthropic", "bedrock", "cohere", "gemini", "huggingface", "openai", "passthrough", "typesafe"}
	require.Equal(t, want, got)
}

func TestClientFormatPassthroughBorrowsTheProviderSection(t *testing.T) {
	// A provider with a section of its own renders on that section's paths.
	require.Equal(t, "openai", ClientFormat("passthrough", "openai"))
	require.Equal(t, "anthropic", ClientFormat("passthrough", "anthropic"))
	require.Equal(t, "bedrock", ClientFormat("passthrough", "bedrock"))
	// Providers with no section of their own expose OpenAI-shaped APIs.
	for _, providerType := range []string{"azure", "mistral", "databricks", "deepseek", ""} {
		require.Equal(t, "openai", ClientFormat("passthrough", providerType), providerType)
	}
	// Every other format ignores the provider type, as before.
	require.Equal(t, "anthropic", ClientFormat("anthropic", "openai"))
	require.Equal(t, "openai", ClientFormat("", "anthropic"))
}

func TestRoutePathPassthroughIsTheBasePath(t *testing.T) {
	require.Equal(t, "/ai", RoutePath("/ai", PassthroughEndpoint))
	require.Equal(t, "/ai", RoutePath("/ai/", PassthroughEndpoint))
	require.Equal(t, "/", RoutePath("/", PassthroughEndpoint))
}

func TestCapabilitiesFor(t *testing.T) {
	// The gemini section covers Gemini and Gemini Enterprise endpoints alike.
	require.Equal(t,
		[]string{"generate", "agentic", "batches", "embeddings", "files", "image", "realtime", "rerank", "video"},
		CapabilitiesFor("gemini", "gemini"))
	// A format whose section is provider-independent.
	require.Equal(t, []string{"rerank"}, CapabilitiesFor("cohere", "cohere"))
	// An unknown format yields nil.
	require.Nil(t, CapabilitiesFor("nope", ""))
}

func TestSectionDerivation(t *testing.T) {
	cases := []struct {
		format, providerType, want string
	}{
		{"openai", "azure", "openai"},
		{"openai", "openai", "openai"},
		{"openai", "anthropic", "openai"}, // openai format translated to anthropic upstream
		{"anthropic", "anthropic", "anthropic"},
		{"bedrock", "bedrock", "bedrock"},
		{"gemini", "gemini", "gemini"},
		{"", "openai", "openai"}, // default format
	}
	for _, tc := range cases {
		got := SectionFor(tc.format, tc.providerType)
		require.Equalf(t, tc.want, got, "SectionFor(%q,%q)", tc.format, tc.providerType)
	}
}

func TestGeminiEnterpriseEndpoints(t *testing.T) {
	// Every gemini capability's full set of specs, primary first. Asserting
	// the whole EndpointSpec (not just PathSuffix) catches a wrong route
	// name, method list, route_type, genai_category, regex flag, or
	// selector default, not only a wrong path.
	const loc = "v1/projects/(?<project_id>[^/]+)/locations/(?<location_id>[^/]+)"
	const betaLoc = "v1beta1/projects/(?<project_id>[^/]+)/locations/(?<location_id>[^/]+)"
	const model = loc + "/publishers/(?<publisher>[^/]+)/models/(?<model_name>[^:/]+)"
	want := map[string][]EndpointSpec{
		"generate": {
			{
				"generate", "v1beta/models/(?<model_name>[^:/]+):(?:generateContent|streamGenerateContent)",
				true, mGetPost, "llm/v1/chat", catTextGen, &geminiPathModelSelectorConfig, true,
			},
			{
				"enterprise-generate", model + ":(?:generateContent|streamGenerateContent)",
				true, mGetPost, "llm/v1/chat", catTextGen, &geminiPathModelSelectorConfig, true,
			},
		},
		"agentic": {
			{
				"responses", "/v1/interactions",
				false, mGetPost, "llm/v1/responses", catTextGen, &defaultBodyModelSelectorConfig, true,
			},
			{
				"beta-responses", "/v1beta/interactions",
				false, mGetPost, "llm/v1/responses", catTextGen, &defaultBodyModelSelectorConfig, true,
			},
			{
				"enterprise-responses", loc + "/interactions",
				true, mGetPost, "llm/v1/responses", catTextGen, &defaultBodyModelSelectorConfig, true,
			},
			{
				"enterprise-beta-responses", betaLoc + "/interactions",
				true, mGetPost, "llm/v1/responses", catTextGen, &defaultBodyModelSelectorConfig, true,
			},
		},
		"embeddings": {
			{
				"embeddings", "v1beta/models/(?<model_name>[^:/]+):(?:embedContent|batchEmbedContents)",
				true, mGetPost, "llm/v1/embeddings", catEmbeddings, &geminiPathModelSelectorConfig, true,
			},
			{
				"enterprise-embeddings", model + ":embedContent",
				true, mGetPost, "llm/v1/embeddings", catEmbeddings, &geminiPathModelSelectorConfig, true,
			},
		},
		"image": {{
			"predict", model + ":predict",
			true, mGetPost, "image/v1/images/generations", catImage, &geminiPathModelSelectorConfig, true,
		}},
		"video": {{
			"predict-long-running", model + ":predictLongRunning",
			true, mGetPost, "video/v1/videos/generations", catVideo, &geminiPathModelSelectorConfig, true,
		}},
		"rerank": {{
			"ranking", loc + "/rankingConfigs/(?<config_name>[^:/]+):rank",
			true, mGetPost, "llm/v1/chat", catTextGen, nil, true,
		}},
		"batches": {
			{"batches", "/v1beta/batches", false, mGetPost, "llm/v1/batches", catTextGen, nil, true},
			{
				"enterprise-batches", loc + "/batchPredictionJobs",
				true, mGetPost, "llm/v1/batches", catTextGen, nil, true,
			},
		},
		"files": {
			{"files", "(?:upload/)?v1beta/files", true, mGetPost, "llm/v1/chat", catTextGen, nil, true},
		},
		// Gemini Live is one WebSocket endpoint, so it has no Gemini
		// Enterprise secondary to pair with.
		"realtime": {{"realtime", "/realtime", false, nil, RealtimeRouteType, catRealtime, nil, true}},
	}
	require.Len(t, EndpointTable["gemini"], len(want), "gemini capabilities")
	for capability, specs := range want {
		got, ok := EndpointsFor("gemini", capability)
		require.True(t, ok, capability)
		require.Equal(t, specs, got, capability)
	}
}

func TestEndpointLookupAndNormalization(t *testing.T) {
	// chat -> generate -> openai chat completions.
	for _, capability := range NormalizeCapability("chat") {
		spec, ok := LookupEndpoint("openai", capability)
		require.True(t, ok, "openai chat lookup ok")
		require.Equal(t, "llm/v1/chat", spec.RouteType, "openai chat route type")
		require.Equal(t, "/chat/completions", spec.PathSuffix, "openai chat path suffix")
	}
	// bare audio fans out to three endpoints.
	require.Len(t, NormalizeCapability("audio"), 3, "NormalizeCapability(audio)")
	// batch alias.
	require.Equal(t, []string{"batches"}, NormalizeCapability("batch"), "NormalizeCapability(batch)")
	video, videoOK := LookupEndpoint("openai", "video")
	require.True(t, videoOK, "openai video lookup ok")
	require.Equal(t, "/videos", video.PathSuffix, "openai video path suffix")
	require.Equal(t, []string{"POST", "OPTIONS"}, video.Methods, "openai video create method")
	// unsupported (section,capability) returns not-ok.
	_, ok := LookupEndpoint("anthropic", "image")
	require.False(t, ok, "expected anthropic image to be unsupported")
}

func TestEndpointsForAndSectionEndpoints(t *testing.T) {
	// bedrock generate is reachable via its primary (converse) spec, the
	// secondary (invoke) spec it shares with audio/speech, and the
	// OpenAI- and Anthropic-compatible endpoints bedrock also serves.
	specs, ok := EndpointsFor("bedrock", "generate")
	require.True(t, ok, "bedrock generate EndpointsFor ok")
	require.Len(t, specs, 4, "bedrock generate has a primary and three secondary specs")
	require.Equal(t, []string{"converse", "invoke", "chat", "messages"},
		[]string{specs[0].RouteLabel, specs[1].RouteLabel, specs[2].RouteLabel, specs[3].RouteLabel},
		"primary is converse, secondaries are invoke, chat, and messages")
	require.Equal(t, EndpointTable["bedrock"]["audio/speech"].Primary, specs[1],
		"generate's invoke spec is reused verbatim from audio/speech")

	// A capability with no secondary endpoints returns just the primary spec.
	specs, ok = EndpointsFor("openai", "generate")
	require.True(t, ok, "openai generate EndpointsFor ok")
	require.Len(t, specs, 1, "openai generate has no secondary specs")

	// An unsupported (section, capability) pair is still not-ok.
	_, ok = EndpointsFor("anthropic", "image")
	require.False(t, ok, "anthropic image EndpointsFor not ok")

	// SectionEndpoints surfaces every secondary spec alongside the primary
	// specs in the section, so scanning callers (revert's endpoint
	// resolution) see them as candidates too.
	all := SectionEndpoints("bedrock")
	want := 0
	for _, entry := range EndpointTable["bedrock"] {
		want += 1 + len(entry.Secondary)
	}
	require.Len(t, all, want, "bedrock section lists every primary and secondary spec")
	seen := map[string]bool{}
	for _, ce := range all {
		seen[ce.Capability+"/"+ce.Spec.RouteLabel] = true
	}
	for _, labelled := range []string{
		"generate/invoke", "generate/chat", "generate/messages", "agentic/responses",
	} {
		require.True(t, seen[labelled], "SectionEndpoints includes the %s secondary spec", labelled)
	}
	require.False(t, seen["agentic/chat"], "agentic has no chat endpoint")

	// The bedrock-runtime Responses API is a secondary endpoint of agentic.
	responses := agenticSpec(t, "responses")
	require.Equal(t, "llm/v1/responses", responses.RouteType)
	require.Equal(t, "/openai/v1/responses", responses.PathSuffix)
	require.Equal(t, mGetPostDelete, responses.Methods)
	require.False(t, responses.IsRegex, "the responses path is a plain prefix route")
	require.Equal(t, catTextGen, responses.GenaiCategory)
	require.NotNil(t, responses.DefaultModelSelectorConfig, "the model travels in the body")

	// Bedrock video follows the AWS async-invoke shape. The model travels in
	// the body. The path carries none.
	video := EndpointTable["bedrock"]["video"].Primary
	require.Equal(t, "async-invoke", video.RouteLabel)
	require.Equal(t, "/async-invoke", video.PathSuffix)
	require.False(t, video.IsRegex, "the async-invoke path is a plain prefix route")
	require.Equal(t, mPost, video.Methods)
	require.Equal(t, "video/v1/videos/generations", video.RouteType)
	require.NotNil(t, video.DefaultModelSelectorConfig)
	require.Equal(t, "modelId", (*video.DefaultModelSelectorConfig)["body_path"],
		"the async-invoke body carries the model id")

	// A section with no secondaries returns exactly the primary specs.
	require.Len(t, SectionEndpoints("anthropic"), len(EndpointTable["anthropic"]),
		"anthropic section has no secondary endpoints")

	specs, ok = EndpointsFor("openai", "image")
	require.True(t, ok)
	require.Len(t, specs, 2, "openai image has generations and edits")
	require.Equal(t, "/images/generations", specs[0].PathSuffix)
	require.Equal(t, "/images/edits", specs[1].PathSuffix)
	require.Equal(t, "image/v1/images/edits", specs[1].RouteType)
	require.NotNil(t, specs[1].DefaultModelSelectorConfig, "the model travels in the multipart body")

	// openai's agentic capability carries the generated lifecycle secondary that
	// serves the ID-addressed Responses operations.
	wantOpenAI := 0
	for _, entry := range EndpointTable["openai"] {
		wantOpenAI += 1 + len(entry.Secondary)
	}
	openAISeen := map[string]bool{}
	for _, ce := range SectionEndpoints("openai") {
		openAISeen[ce.Capability+"/"+ce.Spec.RouteLabel] = true
	}
	require.Len(t, SectionEndpoints("openai"), wantOpenAI,
		"openai section lists every primary and secondary spec")
	require.True(t, openAISeen["agentic/"+ResponsesLifecycleRouteLabel],
		"SectionEndpoints includes the agentic lifecycle secondary spec")
}

func TestSkillsCapability(t *testing.T) {
	// The skills API is a restful CRUD surface on its own route, per provider section.
	for section, wantPath := range map[string]string{"openai": "/skills", "anthropic": "/v1/skills"} {
		spec, ok := LookupEndpoint(section, "skills")
		require.True(t, ok, "%s skills lookup ok", section)
		require.Equal(t, "llm/v1/skills", spec.RouteType, "%s skills route type", section)
		require.Equal(t, "skills", spec.RouteLabel, "%s skills route label", section)
		require.Equal(t, wantPath, spec.PathSuffix, "%s skills path suffix", section)
		require.Equal(t, mGetPostDelete, spec.Methods, "%s skills methods", section)
		require.Equal(t, catTextGen, spec.GenaiCategory, "%s skills category", section)
		// Kong does not support log statistics for skills, and the routes carry no model.
		require.False(t, spec.SupportsLogStatistics, "%s skills log statistics", section)
		require.Nil(t, spec.DefaultModelSelectorConfig, "%s skills model selector", section)
	}
	// No other format serves it.
	_, ok := LookupEndpoint("gemini", "skills")
	require.False(t, ok, "gemini does not serve skills")

	// Passthrough-only: offered only when the provider renders the model's own format.
	require.True(t, RequiresNativeFormat("skills"), "skills requires a native format")
	require.False(t, RequiresNativeFormat("generate"), "generate is converted across formats")
	require.Contains(t, CapabilitiesFor("openai", "openai"), "skills")
	require.Contains(t, CapabilitiesFor("anthropic", "anthropic"), "skills")
	require.NotContains(t, CapabilitiesFor("openai", "anthropic"), "skills")
	require.NotContains(t, CapabilitiesFor("anthropic", "openai"), "skills")
}

func TestRoutePath(t *testing.T) {
	chat, _ := LookupEndpoint("openai", "generate")
	bedrock, _ := LookupEndpoint("bedrock", "generate")
	geminiBatches, _ := LookupEndpoint("gemini", "batches")
	cases := []struct {
		name, base, want string
		spec             EndpointSpec
	}{
		{"plain base", "/ai", "/ai/chat/completions", chat},
		{"root base does not double slash", "/", "/chat/completions", chat},
		{"empty base", "", "/chat/completions", chat},
		{"trailing slash trimmed", "/ai/", "/ai/chat/completions", chat},
		{"gemini batches joins with separator", "/gm", "/gm/v1beta/batches", geminiBatches},
		{"gemini batches root base", "/", "/v1beta/batches", geminiBatches},
		{"regex plain base", "/ai", "~/ai/model/(?<model_name>[^/]+)/converse(?:-stream)?", bedrock},
		{"regex root base", "/", "~/model/(?<model_name>[^/]+)/converse(?:-stream)?", bedrock},
		{"regex base retains one marker", "~/ai", "~/ai/model/(?<model_name>[^/]+)/converse(?:-stream)?", bedrock},
		{"regex root base retains one marker", "~/", "~/model/(?<model_name>[^/]+)/converse(?:-stream)?", bedrock},
		{
			"regex base with non-regex suffix keeps marker",
			"~^/deployments/(?<id>[^/]+)", "~^/deployments/(?<id>[^/]+)/chat/completions", chat,
		},
		{
			"regex base end-anchor stripped before non-regex suffix",
			"~^/deployments/(?<id>[^/]+)$", "~^/deployments/(?<id>[^/]+)/chat/completions", chat,
		},
		{
			"regex base end-anchor stripped before regex suffix",
			"~^/deployments/(?<id>[^/]+)$",
			"~^/deployments/(?<id>[^/]+)/model/(?<model_name>[^/]+)/converse(?:-stream)?",
			bedrock,
		},
		{
			"escaped literal dollar at end is preserved",
			`~^/pay/(?<amt>[0-9]+)\$`, `~^/pay/(?<amt>[0-9]+)\$/chat/completions`, chat,
		},
		{
			"escaped dollar kept while real end-anchor is stripped",
			`~^/pay/(?<amt>\$[0-9]+)$`, `~^/pay/(?<amt>\$[0-9]+)/chat/completions`, chat,
		},
		{
			"escaped backslash before real anchor strips only the anchor",
			`~^/x\\$`, `~^/x\\/chat/completions`, chat,
		},
	}
	for _, tc := range cases {
		require.Equalf(t, tc.want, RoutePath(tc.base, tc.spec), "RoutePath(%q) [%s]", tc.base, tc.name)
	}
}

func TestGeminiAPIEndpoint(t *testing.T) {
	tests := []struct {
		location string
		want     string
	}{
		{"global", "aiplatform.googleapis.com"},
		{"us", "aiplatform.us.rep.googleapis.com"},
		{"eu", "aiplatform.eu.rep.googleapis.com"},
		{"us-central1", "us-central1-aiplatform.googleapis.com"},
		{"europe-west4", "europe-west4-aiplatform.googleapis.com"},
		{"asia-northeast1", "asia-northeast1-aiplatform.googleapis.com"},
	}
	for _, tt := range tests {
		t.Run(tt.location, func(t *testing.T) {
			require.Equal(t, tt.want, GeminiAPIEndpoint(tt.location))
		})
	}
}

func TestGeminiEnterpriseURLHosts(t *testing.T) {
	const v1 = "v1/projects/my-project/locations/"
	tests := []struct {
		name string
		env  GeminiEnv
		want string
	}{
		{
			"global",
			GeminiEnv{ProjectID: "my-project", LocationID: "global"},
			"https://aiplatform.googleapis.com/" + v1 + "global/interactions",
		},
		{
			"us multi-region",
			GeminiEnv{ProjectID: "my-project", LocationID: "us"},
			"https://aiplatform.us.rep.googleapis.com/" + v1 + "us/interactions",
		},
		{
			"eu multi-region",
			GeminiEnv{ProjectID: "my-project", LocationID: "eu"},
			"https://aiplatform.eu.rep.googleapis.com/" + v1 + "eu/interactions",
		},
		{
			"region",
			GeminiEnv{ProjectID: "my-project", LocationID: "us-central1"},
			"https://us-central1-aiplatform.googleapis.com/" + v1 + "us-central1/interactions",
		},
		{
			"explicit endpoint",
			GeminiEnv{
				ProjectID: "my-project", LocationID: "europe-west4",
				APIEndpoint: "https://gemini.internal.example.com",
			},
			"https://gemini.internal.example.com/" + v1 + "europe-west4/interactions",
		},
		{
			"explicit endpoint without scheme",
			GeminiEnv{
				ProjectID: "my-project", LocationID: "europe-west4",
				APIEndpoint: "gemini.internal.example.com",
			},
			"https://gemini.internal.example.com/" + v1 + "europe-west4/interactions",
		},
		{
			"explicit endpoint with trailing slash",
			GeminiEnv{
				ProjectID: "my-project", LocationID: "europe-west4",
				APIEndpoint: "gemini.internal.example.com/",
			},
			"https://gemini.internal.example.com/" + v1 + "europe-west4/interactions",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, geminiEnterpriseURL(tt.env, "v1"))
		})
	}
}

func geminiInteractionsSpec(t *testing.T, label string) EndpointSpec {
	t.Helper()
	for _, ce := range SectionEndpoints("gemini") {
		if ce.Spec.RouteLabel == label {
			return ce.Spec
		}
	}
	t.Fatalf("no gemini endpoint %q", label)
	return EndpointSpec{}
}

func TestEndpointUpstreamURLBaseURL(t *testing.T) {
	enterprise := map[string]any{"gcp_environment": map[string]any{
		"project_id": "my-project", "location_id": "us-central1",
	}}
	withBase := func(opts map[string]any, base string) map[string]any {
		out := map[string]any{UpstreamBaseURLOption: base}
		for k, v := range opts {
			out[k] = v
		}
		return out
	}
	const regionPath = "/v1/projects/my-project/locations/us-central1/interactions"
	tests := []struct {
		name  string
		label string
		opts  map[string]any
		want  string
	}{
		{"public default host", "responses", nil, "https://generativelanguage.googleapis.com/v1/interactions"},
		{
			"public base", "responses", withBase(nil, "https://proxy.example.com"),
			"https://proxy.example.com/v1/interactions",
		},
		{
			"public base with path and trailing slash", "beta-responses",
			withBase(nil, "https://proxy.example.com/google/"),
			"https://proxy.example.com/google/v1beta/interactions",
		},
		{
			"enterprise default host", "enterprise-responses", enterprise,
			"https://us-central1-aiplatform.googleapis.com" + regionPath,
		},
		{
			"enterprise base", "enterprise-responses", withBase(enterprise, "https://vertex.example.com"),
			"https://vertex.example.com" + regionPath,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := geminiInteractionsSpec(t, tt.label)
			got, ok := EndpointUpstreamURL("gemini", spec, tt.opts)
			require.True(t, ok)
			require.Equal(t, tt.want, got)

			base, ok := EndpointUpstreamBaseURL("gemini", spec, tt.opts, got)
			require.True(t, ok)
			want, _ := tt.opts[UpstreamBaseURLOption].(string)
			require.Equal(t, strings.TrimRight(want, "/"), base)
		})
	}
}

func TestEndpointUpstreamBaseURLRejects(t *testing.T) {
	spec := geminiInteractionsSpec(t, "responses")
	for _, url := range []string{
		"https://proxy.example.com/v1beta/interactions",
		"/v1/interactions",
		"https://proxy.example.com/v1/interactions/abc",
	} {
		t.Run(url, func(t *testing.T) {
			_, ok := EndpointUpstreamBaseURL("gemini", spec, nil, url)
			require.False(t, ok)
		})
	}
	_, ok := EndpointUpstreamBaseURL("openai", spec, nil, "https://proxy.example.com/v1/interactions")
	require.False(t, ok)
}

func TestGeminiEnvInvalidField(t *testing.T) {
	tests := []struct {
		name string
		env  GeminiEnv
		want string
	}{
		{"valid regional", GeminiEnv{ProjectID: "my-project", LocationID: "us-central1"}, ""},
		{"valid global", GeminiEnv{ProjectID: "my-project", LocationID: "global"}, ""},
		{"valid domain-scoped project", GeminiEnv{ProjectID: "example.com:my-project", LocationID: "global"}, ""},
		{"unset", GeminiEnv{}, ""},
		{"project with slash", GeminiEnv{ProjectID: "my/project", LocationID: "global"}, "project_id"},
		{"project with uppercase", GeminiEnv{ProjectID: "My-Project", LocationID: "global"}, "project_id"},
		{"project too short", GeminiEnv{ProjectID: "abc", LocationID: "global"}, "project_id"},
		{"location with dot", GeminiEnv{ProjectID: "my-project", LocationID: "evil.example.com"}, "location_id"},
		{"location with slash", GeminiEnv{ProjectID: "my-project", LocationID: "us/central1"}, "location_id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, tt.env.InvalidField())
		})
	}
}

func TestVideoLifecycleRoutes(t *testing.T) {
	openai, ok := VideoLifecycleRouteFor("openai")
	require.True(t, ok)
	require.Equal(t, []string{"GET", "DELETE"}, openai.Methods)

	bedrock, ok := VideoLifecycleRouteFor("bedrock")
	require.True(t, ok)
	require.Equal(t, []string{"GET"}, bedrock.Methods)
	require.Contains(t, bedrock.Label, "async-invoke")

	_, ok = VideoLifecycleRouteFor("gemini")
	require.False(t, ok, "gemini serves the job status on the video route")
}
