package flow

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// PlanScenario describes one hypothetical execution starting at an Advanced
// Flow trigger or manual start. Conditions are supplied final branch choices
// (after inversion); actions default to success unless overridden. It never
// reads device state, evaluates card logic, or executes actions.
type PlanScenario struct {
	Name       string            `json:"name"`
	Start      string            `json:"start"`
	Conditions map[string]*bool  `json:"conditions,omitempty"`
	Actions    map[string]string `json:"actions,omitempty"`
	// A nil slice skips the assertion. An explicit empty array asserts that
	// no action is reached. Action membership, not runtime order, is checked.
	ExpectActions []string `json:"expectActions"`
}

// PlanScenarioResult records deterministic graph traversal, not actual Homey
// scheduling. BlockedAll lists joins that received some, but not all, signals.
type PlanScenarioResult struct {
	Name       string   `json:"name"`
	Visited    []string `json:"visited"`
	Actions    []string `json:"actions"`
	BlockedAll []string `json:"blockedAll,omitempty"`
}

// SimulatePlan walks a validated Advanced Flow using supplied observations. It
// fails closed on timing cards and repeat activations, including multi-arrival
// ANY joins, rather than guessing Homey runtime behavior.
func SimulatePlan(document map[string]any, scenarios []PlanScenario) ([]PlanScenarioResult, error) {
	if len(scenarios) == 0 {
		return nil, fmt.Errorf("provide at least one scenario")
	}
	report := Validate(document, true)
	if !report.Valid() {
		issue := report.Errors[0]
		return nil, fmt.Errorf("cannot simulate invalid flow: %s: %s", issue.Path, issue.Message)
	}
	rawCards, _ := objectAt(document, "cards")
	cards := make(map[string]map[string]any, len(rawCards))
	for id, raw := range rawCards {
		cards[id], _ = raw.(map[string]any)
	}

	names := make(map[string]bool, len(scenarios))
	results := make([]PlanScenarioResult, 0, len(scenarios))
	for i, scenario := range scenarios {
		key := strings.TrimSpace(scenario.Name)
		if key == "" || names[key] {
			return nil, fmt.Errorf("scenario %d needs a non-empty, unique name", i+1)
		}
		names[key] = true
		result, err := simulateScenario(cards, scenario)
		if err != nil {
			return nil, fmt.Errorf("scenario %q: %w", scenario.Name, err)
		}
		results = append(results, result)
	}
	return results, nil
}

type planSignal struct {
	target string
	source string
	port   string
}

func validateScenario(cards map[string]map[string]any, scenario PlanScenario) error {
	startType := cards[scenario.Start]["type"]
	if startType != "start" && startType != "trigger" {
		return fmt.Errorf("start must name an existing trigger or start card, got %q", scenario.Start)
	}

	keys := make([]string, 0, len(scenario.Conditions))
	for id := range scenario.Conditions {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	for _, id := range keys {
		if cards[id]["type"] != "condition" || scenario.Conditions[id] == nil {
			return fmt.Errorf("condition %q must name a condition card and specify true or false", id)
		}
	}

	keys = make([]string, 0, len(scenario.Actions))
	for id := range scenario.Actions {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	for _, id := range keys {
		outcome := scenario.Actions[id]
		if cards[id]["type"] != "action" || (outcome != "success" && outcome != "error") {
			return fmt.Errorf("action %q must name an action card and specify success or error", id)
		}
	}

	seen := make(map[string]bool, len(scenario.ExpectActions))
	for _, id := range scenario.ExpectActions {
		if cards[id]["type"] != "action" || seen[id] {
			return fmt.Errorf("expected action %q must name a unique action card", id)
		}
		seen[id] = true
	}
	return nil
}

func simulateScenario(cards map[string]map[string]any, scenario PlanScenario) (PlanScenarioResult, error) {
	result := PlanScenarioResult{Name: scenario.Name, Visited: []string{}, Actions: []string{}}
	if err := validateScenario(cards, scenario); err != nil {
		return result, err
	}

	queue := []planSignal{{target: scenario.Start}}
	visited := make(map[string]bool, len(cards))
	allSignals := make(map[string]map[string]bool)
	for i := 0; i < len(queue); i++ {
		signal := queue[i]
		id := signal.target
		if visited[id] {
			return result, fmt.Errorf("repeated activation at card %q (cycle or ambiguous join)", id)
		}
		card := cards[id]
		cardType, _ := card["type"].(string)
		port := "outputSuccess"
		switch cardType {
		case "trigger", "start", "any":
			// A single arrival into ANY is supported. Further arrivals will
			// fail the repeat-activation guard above.
		case "condition":
			outcome := scenario.Conditions[id]
			if outcome == nil {
				return result, fmt.Errorf("provide a boolean outcome for reached condition %q", id)
			}
			if *outcome {
				port = "outputTrue"
			} else {
				port = "outputFalse"
			}
		case "action":
			result.Actions = append(result.Actions, id)
			if scenario.Actions[id] == "error" {
				port = "outputError"
			}
		case "all":
			required, _ := stringArray(card["input"])
			input := signal.source + "::" + signal.port
			if !contains(required, input) {
				return result, fmt.Errorf("all card %q received an unlisted input %q", id, input)
			}
			arrived := allSignals[id]
			if arrived == nil {
				arrived = make(map[string]bool, len(required))
				for _, expected := range required {
					if _, exists := arrived[expected]; exists {
						return result, fmt.Errorf("all card %q lists input %q more than once", id, expected)
					}
					arrived[expected] = false
				}
				allSignals[id] = arrived
			}
			if arrived[input] {
				return result, fmt.Errorf("all card %q received input %q more than once", id, input)
			}
			arrived[input] = true
			ready := true
			for _, expected := range required {
				if !arrived[expected] {
					ready = false
					break
				}
			}
			if !ready {
				continue
			}
			delete(allSignals, id)
		default:
			return result, fmt.Errorf("reached unsupported %q card %q; timing and other runtime semantics are not simulated", cardType, id)
		}

		visited[id] = true
		result.Visited = append(result.Visited, id)
		targets, _ := stringArray(card[port])
		for _, target := range targets {
			queue = append(queue, planSignal{target: target, source: id, port: port})
		}
	}

	for id := range allSignals {
		result.BlockedAll = append(result.BlockedAll, id)
	}
	sort.Strings(result.BlockedAll)
	if scenario.ExpectActions != nil {
		want := slices.Clone(scenario.ExpectActions)
		got := slices.Clone(result.Actions)
		sort.Strings(want)
		sort.Strings(got)
		if !slices.Equal(want, got) {
			return result, fmt.Errorf("expected actions %q, reached %q", want, got)
		}
	}
	return result, nil
}
