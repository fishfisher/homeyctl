package flow

import (
	"strings"
	"testing"
)

func TestPlanReferencesFailOnAmbiguousTarget(t *testing.T) {
	doc := map[string]any{"cards": map[string]any{"target": map[string]any{"type": "action", "id": "homey:device:{{device:Gang}}:off"}}}
	inv := PlanInventory{Devices: map[string]PlanReference{"one": {Name: "Gang"}, "two": {Name: "gang"}}}
	if err := ResolvePlanReferences(doc, inv); err == nil || !strings.Contains(err.Error(), "ambiguous device") {
		t.Fatalf("expected ambiguous device, got %v", err)
	}
}

func TestResolvePlanArgumentAndKeepNotesLiteral(t *testing.T) {
	card := map[string]any{"type": "condition", "id": "homey:manager:logic:equal_boolean", "droptoken": "homey:manager:logic|{{logic:Master}}", "args": map[string]any{"variable": map[string]any{"$logic": "Master"}}}
	note := map[string]any{"type": "note", "value": "{{device:missing}}"}
	doc := map[string]any{"cards": map[string]any{"target": card, "note": note}}
	inv := PlanInventory{Variables: map[string]PlanReference{"selected": {Name: "Master"}}}
	if err := ResolvePlanReferences(doc, inv); err != nil {
		t.Fatal(err)
	}
	if card["droptoken"] != "homey:manager:logic|selected" || note["value"] != "{{device:missing}}" {
		t.Fatalf("incorrect token resolution: %v; %v", card, note)
	}
	variable := card["args"].(map[string]any)["variable"].(map[string]any)
	if variable["id"] != "selected" || variable["name"] != "Master" {
		t.Fatalf("wrong argument: %v", variable)
	}
}
