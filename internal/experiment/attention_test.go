package experiment

import "testing"

func TestAttentionClassifiesPullSignals(t *testing.T) {
	if got := Attention("preempted", "machine was preempted", "", "preempted"); got != "preempted" {
		t.Fatalf("preempted = %q", got)
	}
	if got := Attention("", "selected region has no_stock", "", ""); got != "no_stock" {
		t.Fatalf("no_stock = %q", got)
	}
	if got := Attention("", "", "", "owner_stop"); got != "stopped" {
		t.Fatalf("stopped = %q", got)
	}
	if got := Attention("command_failed", "experiment command exited with code 1", "", ""); got != "" {
		t.Fatalf("ordinary failure = %q", got)
	}
}

func TestListAttentionStaysCompact(t *testing.T) {
	view := View{State: "failed", FailureCode: strPtr("preempted"), FailureReason: strPtr("preempted")}
	view.ExecutionContext.Backend = "autodl_elastic"
	applyAttention(&view, "preempted")
	view.FlexNotice = nil
	if !view.NeedsDetail || view.Attention != "preempted" || view.FlexNotice != nil {
		t.Fatalf("compact = %+v", view)
	}
	notice := flexNotice(view, "preempted")
	if notice == nil || !notice.Replaceable || notice.ReplaceTool != "replace_flex_training" || notice.StopReason != "preempted" {
		t.Fatalf("notice = %+v", notice)
	}
	view.ExecutionContext.Backend = "ssh_cloud"
	if flexNotice(view, "preempted").Replaceable {
		t.Fatal("ssh cloud was marked replaceable")
	}
}

func strPtr(value string) *string { return &value }
