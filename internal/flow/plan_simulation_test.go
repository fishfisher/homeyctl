package flow

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func simulationGraph(t *testing.T, cards string) map[string]any {
	t.Helper()
	var document map[string]any
	if err := json.Unmarshal([]byte(`{"name":"simulation example","cards":`+cards+`}`), &document); err != nil {
		t.Fatal(err)
	}
	return document
}

func simulationScenarios(t *testing.T, input string) []PlanScenario {
	t.Helper()
	var scenarios []PlanScenario
	if err := json.Unmarshal([]byte(input), &scenarios); err != nil {
		t.Fatal(err)
	}
	return scenarios
}

func TestSimulatePlanHeatingBranches(t *testing.T) {
	graph := simulationGraph(t, `{
		"entry":{"type":"trigger","id":"homey:leave","x":0,"y":0,"outputSuccess":["holiday"]},
		"holiday":{"type":"condition","id":"homey:holiday","x":350,"y":0,"outputTrue":["use-holiday"],"outputFalse":["away"]},
		"away":{"type":"condition","id":"homey:away","inverted":true,"x":700,"y":0,"outputTrue":["use-away"],"outputFalse":["use-home"]},
		"use-away":{"type":"action","id":"homey:use-away","x":1050,"y":0,"outputError":["record-error"]},
		"use-home":{"type":"action","id":"homey:use-home","x":1050,"y":100},
		"use-holiday":{"type":"action","id":"homey:use-holiday","x":700,"y":100},
		"record-error":{"type":"action","id":"homey:record-error","x":1400,"y":0}
	}`)
	scenarios := simulationScenarios(t, `[
		{"name":"last person leaves","start":"entry","conditions":{"holiday":false,"away":true},"expectActions":["use-away"]},
		{"name":"first person arrives","start":"entry","conditions":{"holiday":false,"away":false},"expectActions":["use-home"]},
		{"name":"holiday stops presence logic","start":"entry","conditions":{"holiday":true},"expectActions":["use-holiday"]},
		{"name":"plan action fails","start":"entry","conditions":{"holiday":false,"away":true},"actions":{"use-away":"error"},"expectActions":["record-error","use-away"]}
	]`)
	results, err := SimulatePlan(graph, scenarios)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != len(scenarios) || !slices.Equal(results[3].Actions, []string{"use-away", "record-error"}) {
		t.Fatalf("unexpected traversal: %+v", results)
	}
}

func TestSimulatePlanAllWaitsForExactPorts(t *testing.T) {
	graph := simulationGraph(t, `{
		"entry":{"type":"start","x":0,"y":0,"outputSuccess":["branch","check"]},
		"branch":{"type":"condition","id":"homey:branch","x":350,"y":0,"outputTrue":["join"]},
		"check":{"type":"condition","id":"homey:check","x":350,"y":100,"outputFalse":["join"]},
		"join":{"type":"all","input":["branch::outputTrue","check::outputFalse"],"x":700,"y":0,"outputSuccess":["action"]},
		"action":{"type":"action","id":"homey:action","x":1050,"y":0}
	}`)
	scenarios := simulationScenarios(t, `[
		{"name":"both ports","start":"entry","conditions":{"branch":true,"check":false},"expectActions":["action"]},
		{"name":"only one port","start":"entry","conditions":{"branch":true,"check":true},"expectActions":[]}
	]`)
	results, err := SimulatePlan(graph, scenarios)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(results[0].Visited, []string{"entry", "branch", "check", "join", "action"}) ||
		!slices.Equal(results[1].BlockedAll, []string{"join"}) || len(results[1].Actions) != 0 {
		t.Fatalf("unexpected join result: %+v", results)
	}
}

func TestSimulatePlanRejectsUnsafeOrAmbiguousCases(t *testing.T) {
	base := `{
		"entry":{"type":"start","x":0,"y":0,"outputSuccess":["branch"]},
		"branch":{"type":"condition","id":"homey:branch","x":350,"y":0,"outputTrue":["action"]},
		"action":{"type":"action","id":"homey:action","x":700,"y":0}
	}`
	for _, tc := range []struct{ name, graph, scenario, err string }{
		{"no start", base, `{"name":"test","conditions":{"branch":true}}`, "start must name"},
		{"no outcome", base, `{"name":"test","start":"entry"}`, "provide a boolean outcome"},
		{"null outcome", base, `{"name":"test","start":"entry","conditions":{"branch":null}}`, "specify true or false"},
		{"incorrect assertion", base, `{"name":"test","start":"entry","conditions":{"branch":true},"expectActions":[]}`, "expected actions"},
		{"typo in action outcome", base, `{"name":"test","start":"entry","conditions":{"branch":true},"actions":{"action":"ok"}}`, "specify success or error"},
		{"cycle", strings.Replace(base, `"x":700,"y":0}`, `"x":700,"y":0,"outputSuccess":["branch"]}`, 1),
			`{"name":"test","start":"entry","conditions":{"branch":true}}`, "repeated activation"},
		{"unsupported timing", `{
			"entry":{"type":"start","x":0,"y":0,"outputSuccess":["wait"]},
			"wait":{"type":"delay","x":350,"y":0,"args":{"delay":{"number":"1","multiplier":60}}}
		}`, `{"name":"test","start":"entry"}`, "unsupported \"delay\" card"},
		{"ambiguous ANY arrivals", `{
			"entry":{"type":"start","x":0,"y":0,"outputSuccess":["a","b"]},
			"a":{"type":"action","id":"homey:a","x":350,"y":0,"outputSuccess":["join"]},
			"b":{"type":"action","id":"homey:b","x":350,"y":100,"outputSuccess":["join"]},
			"join":{"type":"any","x":700,"y":0}
		}`, `{"name":"test","start":"entry"}`, "ambiguous join"},
		{"invalid output", strings.Replace(base, `"outputTrue":["action"]`, `"outputTrue":["missing"]`, 1),
			`{"name":"test","start":"entry","conditions":{"branch":true}}`, "cannot simulate invalid flow"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := SimulatePlan(simulationGraph(t, tc.graph), simulationScenarios(t, "["+tc.scenario+"]"))
			if err == nil || !strings.Contains(err.Error(), tc.err) || result != nil {
				t.Fatalf("expected %q but got %v, %v", tc.err, result, err)
			}
		})
	}
}

func TestSimulatePlanAnyAllowsOneAlternative(t *testing.T) {
	graph := simulationGraph(t, `{
		"entry":{"type":"start","x":0,"y":0,"outputSuccess":["choose"]},
		"choose":{"type":"condition","id":"homey:choose","x":350,"y":0,"outputTrue":["join"],"outputFalse":["join"]},
		"join":{"type":"any","x":700,"y":0,"outputSuccess":["action"]},
		"action":{"type":"action","id":"homey:action","x":1050,"y":0}
	}`)
	scenarios := simulationScenarios(t, `[
		{"name":"true port","start":"entry","conditions":{"choose":true},"expectActions":["action"]},
		{"name":"false port","start":"entry","conditions":{"choose":false},"expectActions":["action"]}
	]`)
	result, err := SimulatePlan(graph, scenarios)
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range result {
		if !slices.Equal(scenario.Visited, []string{"entry", "choose", "join", "action"}) {
			t.Fatalf("unexpected traversal: %+v", scenario)
		}
	}
}

func TestSimulatePlanRejectsDuplicateAllInput(t *testing.T) {
	graph := simulationGraph(t, `{
		"entry":{"type":"start","x":0,"y":0,"outputSuccess":["join"]},
		"join":{"type":"all","input":["entry::outputSuccess","entry::outputSuccess"],"x":350,"y":0}
	}`)
	scenarios := simulationScenarios(t, `[{"name":"duplicate","start":"entry"}]`)
	if _, err := SimulatePlan(graph, scenarios); err == nil || !strings.Contains(err.Error(), "more than once") {
		t.Fatalf("expected duplicate input error, got %v", err)
	}
}
