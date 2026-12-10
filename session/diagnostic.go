package session

import "encoding/json"

// ModelDiagnostic returns only fixed, safe messages for model failures.
func ModelDiagnostic(code, reason string) string {
	name := "Model request failed"
	if code == "specialist_failed" {
		name = "Review specialist failed"
	}
	if code == "model_timeout" {
		reason = "timeout"
	}
	switch reason {
	case "authentication":
		return name + ": authentication was rejected; check the credential environment variable and service authorization, then explicitly retry."
	case "rate_limit":
		return name + ": service rate limit reached; wait and explicitly retry."
	case "configuration":
		return name + ": service rejected the request; check the model name and service address, then explicitly retry."
	case "service":
		return name + ": model service error; check service status, then explicitly retry."
	case "network":
		return name + ": network connection failed; check the service address and connectivity, then explicitly retry."
	case "timeout":
		return name + ": timed out; check service connectivity and timeout, then explicitly retry."
	case "canceled":
		return name + ": request canceled; check session state before explicitly retrying."
	default:
		return name + ": cause unknown; check model configuration and service status, then explicitly retry."
	}
}

func safeDiagnosticData(eventType string, raw []byte) []byte {
	if eventType == "callback_failed" {
		var detail struct {
			StepID string `json:"step_id"`
		}
		_ = json.Unmarshal(raw, &detail)
		result, _ := json.Marshal(struct {
			StepID  string `json:"step_id,omitempty"`
			Message string `json:"message"`
		}{detail.StepID, "agent callback failed; see failure diagnostic"})
		return result
	}
	if eventType != "failure_diagnostic" && eventType != "model_failed" && eventType != "specialist_failed" {
		return raw
	}
	var detail struct {
		Code   string `json:"code"`
		Reason string `json:"reason"`
		StepID string `json:"step_id"`
	}
	if json.Unmarshal(raw, &detail) != nil {
		return raw
	}
	if eventType == "model_failed" && detail.Code == "" {
		detail.Code = "model_request_failed"
	}
	if eventType == "specialist_failed" && detail.Code == "" {
		detail.Code = "specialist_failed"
	}
	switch detail.Code {
	case "model_timeout", "model_request_failed", "specialist_failed":
	default:
		return raw
	}
	switch detail.Reason {
	case "authentication", "rate_limit", "configuration", "service", "network", "timeout", "canceled":
	default:
		detail.Reason = "unknown"
	}
	result, _ := json.Marshal(struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Reason  string `json:"reason"`
		StepID  string `json:"step_id,omitempty"`
	}{detail.Code, ModelDiagnostic(detail.Code, detail.Reason), detail.Reason, detail.StepID})
	return result
}
