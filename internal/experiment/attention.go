package experiment

import "strings"

// Attention classifies a pull-mode signal the Agent should read in get_experiment.
// Empty means the compact list row is enough.
func Attention(failureCode, failureReason, providerStatus, stopReason string) string {
	blob := strings.ToLower(strings.Join([]string{failureCode, failureReason, providerStatus, stopReason}, " "))
	switch {
	case strings.Contains(blob, "preempt") || strings.Contains(blob, "抢占") || strings.Contains(blob, "reclaim") || strings.Contains(blob, "evict"):
		return "preempted"
	case strings.Contains(blob, "no_stock") || strings.Contains(blob, "no stock") || strings.Contains(blob, "out of stock") || strings.Contains(blob, "没货") || strings.Contains(blob, "gpu_capacity"):
		return "no_stock"
	case strings.TrimSpace(stopReason) != "" || attentionStopCode(failureCode):
		return "stopped"
	default:
		return ""
	}
}

func attentionStopCode(code string) bool {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "cancelled", "emergency_stop", "runtime_timeout", "owner_stop", "provision_timeout", "provider_error":
		return true
	default:
		return false
	}
}

func applyAttention(view *View, stopReason string) {
	if view == nil {
		return
	}
	code := ""
	if view.FailureCode != nil {
		code = *view.FailureCode
	}
	reason := ""
	if view.FailureReason != nil {
		reason = *view.FailureReason
	}
	status := ""
	if view.ProviderStatus != nil {
		status = *view.ProviderStatus
	}
	view.Attention = Attention(code, reason, status, stopReason)
	view.NeedsDetail = view.Attention != ""
}

func flexNotice(view View, stopReason string) *FlexNotice {
	if !view.NeedsDetail {
		return nil
	}
	detail := strings.TrimSpace(stopReason)
	if view.FailureReason != nil && strings.TrimSpace(*view.FailureReason) != "" {
		if detail == "" {
			detail = strings.TrimSpace(*view.FailureReason)
		} else if !strings.Contains(detail, strings.TrimSpace(*view.FailureReason)) {
			detail = detail + ": " + strings.TrimSpace(*view.FailureReason)
		}
	}
	if detail == "" {
		detail = "Call get_experiment for the stop reason. This process does not push job events."
	}
	replaceable := view.ExecutionContext.Backend == "autodl_elastic" && replaceableAttention(view)
	notice := &FlexNotice{
		Attention: view.Attention, StopReason: strings.TrimSpace(stopReason), Detail: detail, Replaceable: replaceable,
	}
	if replaceable {
		notice.ReplaceTool = "replace_flex_training"
	}
	return notice
}

func replaceableAttention(view View) bool {
	switch view.State {
	case "failed", "provider_error", "timed_out":
		return true
	case "cancelled":
		return view.Attention == "preempted" || view.Attention == "no_stock"
	default:
		return view.Attention == "preempted" || view.Attention == "no_stock"
	}
}
