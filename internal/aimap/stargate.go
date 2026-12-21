package aimap

import "github.com/Kong/ai-deck-converter/internal/aigw"

// KongInferenceProvider is the Kong Inference provider type.
const KongInferenceProvider = aigw.KongInferenceProvider

// KongStargatePluginProvider is the Kong plugin provider value.
const KongStargatePluginProvider = "kong_stargate"

// StargateResponsesRouteTag marks an automatic strip_path change.
const StargateResponsesRouteTag = "aigw:stargate-responses"

// KongStargateLaunchRegion is the only supported Kong Inference region.
const KongStargateLaunchRegion = aigw.KongStargateLaunchRegion

// KongStargateEndpointURL gives the default URL for a Stargate operation.
func KongStargateEndpointURL(format string, spec EndpointSpec, region string) (string, bool) {
	if region != KongStargateLaunchRegion {
		return "", false
	}
	var path string
	switch {
	case format == "openai" && spec.RouteLabel == "chat":
		path = "/v1/chat/completions"
	case format == "openai" && spec.RouteLabel == "responses":
		path = "/v1/responses"
	case format == "anthropic" && spec.RouteLabel == "messages":
		path = "/v1/messages"
	default:
		return "", false
	}
	return "https://" + region + ".inference.konghq.com" + path, true
}
