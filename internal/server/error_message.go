package server

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

func fixedUpstreamErrorMessage(class string) string {
	switch class {
	case codeStreamTimeLimit, codeAccountSuspended, codeShutdown:
		_, msg, _ := limitErrorDetail(class)
		return msg
	case "upstream_timeout":
		return "Upstream request timed out"
	case "upstream_unreachable":
		return "Could not reach upstream provider"
	case "upstream_read_error":
		return "Could not read upstream provider response"
	case "empty_response":
		return "The upstream provider returned no content"
	case "upstream_stream_error":
		return "The upstream provider reported a stream error"
	case "upstream_stream_incomplete":
		return "The upstream provider reported an incomplete response"
	case "upstream_stream_eof":
		return "The upstream stream ended before completion"
	case "upstream_response_too_large":
		return "Upstream provider response exceeded Tiller's size limit"
	case "context_limit_exceeded":
		return "The request exceeds this target's context window. Shorten the conversation or use a target with a larger context window."
	case "reasoning_roundtrip_required":
		return "The upstream provider requires the reasoning_content from earlier assistant turns to be passed back when tools are used. Include each prior assistant message's reasoning_content in the conversation and retry."
	case "model_not_found":
		return "The requested model was not found or is not configured"
	case "database_error":
		return "Internal database error while resolving the request"
	case "client_cancelled":
		return "The client cancelled the request"
	case "client_timeout":
		return "The client request timed out"
	case "translation_error":
		return "Failed to translate the request for the upstream provider"
	case "unsupported_feature":
		return "The request uses a feature not supported by the upstream provider"
	case "invalid_request":
		return "The request was rejected as invalid"
	case "upstream_error":
		return "The upstream provider returned an error"
	case "provider_oauth_not_connected":
		return "The upstream provider needs to be connected through OAuth"
	case "provider_oauth_reconnect_required":
		return "The upstream provider needs to be reconnected through OAuth"
	case "provider_oauth_unavailable":
		return "The upstream provider's OAuth credentials are temporarily unavailable"
	case "protocol_unavailable":
		return "No compatible protocol is available for this request"
	case "free_model_requires_keyless":
		return "This OpenCode free-tier model must be served without a credential"
	case "free_tier_rejected":
		return "OpenCode declined the free-tier request for third-party relay"
	case "virtual_model_unavailable":
		return "All targets for the virtual model are currently unavailable"
	case "model_unavailable":
		return "The requested model is currently unavailable"
	case "invalid_upstream":
		return "The upstream provider endpoint could not be resolved"
	default:
		return httpStatusErrorMessage(class)
	}
}

// httpStatusErrorMessage translates a dynamic http_<code> failure class
// (e.g. http_429) into "HTTP 429: Too Many Requests" using the standard
// library's status text. Unknown codes fall back to the numeric form and
// anything that isn't an http_ class returns "".
func httpStatusErrorMessage(class string) string {
	code, ok := strings.CutPrefix(class, "http_")
	if !ok {
		return ""
	}
	status, err := strconv.Atoi(code)
	if err != nil {
		return ""
	}
	if text := http.StatusText(status); text != "" {
		return fmt.Sprintf("HTTP %d: %s", status, text)
	}
	return fmt.Sprintf("HTTP %d", status)
}

func strPtrIfNonEmpty(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
