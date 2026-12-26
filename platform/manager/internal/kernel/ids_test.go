package kernel

import "testing"

func TestIdentifiersAreDistinctTypesWithTheirTextForm(t *testing.T) {
	if got := ConversationName("calm-river").String(); got != "calm-river" {
		t.Fatalf("name = %q", got)
	}
	if got := ConversationID("uid-1").String(); got != "uid-1" {
		t.Fatalf("id = %q", got)
	}
	if got := CorrelationID("alert-7").String(); got != "alert-7" {
		t.Fatalf("correlation = %q", got)
	}
	if got := ModuleName("wiring").String(); got != "wiring" {
		t.Fatalf("module = %q", got)
	}
}
