package flow

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

type PlanReference struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type PlanInventory struct {
	Devices   map[string]PlanReference `json:"devices"`
	Variables map[string]PlanReference `json:"variables"`
}

var planReferenceRE = regexp.MustCompile(`\{\{(device|logic):([^{}]+)\}\}`)
var referenceIDRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

func (inv PlanInventory) lookup(kind, name string) (PlanReference, error) {
	entries := inv.Devices
	if kind == "logic" {
		entries = inv.Variables
	}
	var matches []string
	var selected PlanReference
	for key, item := range entries {
		if item.ID == "" {
			item.ID = key
		}
		if strings.EqualFold(strings.TrimSpace(item.Name), strings.TrimSpace(name)) {
			if !referenceIDRE.MatchString(item.ID) {
				return PlanReference{}, fmt.Errorf("invalid ID for %s %q", kind, name)
			}
			matches = append(matches, item.ID)
			selected = item
		}
	}
	sort.Strings(matches)
	if len(matches) == 0 {
		return PlanReference{}, fmt.Errorf("no %s named %q; provide an inventory or check the name", kind, name)
	}
	if len(matches) > 1 {
		return PlanReference{}, fmt.Errorf("ambiguous %s %q (%s); use a verified literal ID", kind, name, strings.Join(matches, ", "))
	}
	return selected, nil
}

// ResolvePlanReferences changes only executable fields, not note text. Symbols
// are explicit: {{device:Name}} / {{logic:Name}} for identifiers, and
// {"$device":"Name"} / {"$logic":"Name"} for a simple id/name argument.
// Autocomplete objects with app-specific fields should be provided verbatim.
func ResolvePlanReferences(document map[string]any, inv PlanInventory) error {
	cards, ok := document["cards"].(map[string]any)
	if !ok {
		return fmt.Errorf("flow plan requires an Advanced Flow cards object")
	}
	ids := make([]string, 0, len(cards))
	for id := range cards {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		card, _ := cards[id].(map[string]any)
		if card["type"] == "note" {
			continue
		}
		for _, key := range []string{"id", "droptoken", "args"} {
			if v, exists := card[key]; exists {
				if key != "args" {
					if _, ok := v.(string); !ok {
						return fmt.Errorf("cards.%s.%s must be a string", id, key)
					}
				}
				resolved, err := inv.resolveValue(v)
				if err != nil {
					return fmt.Errorf("cards.%s.%s: %w", id, key, err)
				}
				card[key] = resolved
			}
		}
	}
	return nil
}

func (inv PlanInventory) resolveValue(value any) (any, error) {
	switch v := value.(type) {
	case string:
		var resolveErr error
		out := planReferenceRE.ReplaceAllStringFunc(v, func(token string) string {
			if resolveErr != nil {
				return token
			}
			parts := planReferenceRE.FindStringSubmatch(token)
			ref, err := inv.lookup(parts[1], parts[2])
			resolveErr = err
			return ref.ID
		})
		if resolveErr != nil {
			return nil, resolveErr
		}
		if strings.Contains(out, "{{device:") || strings.Contains(out, "{{logic:") {
			return nil, fmt.Errorf("malformed named reference")
		}
		return out, nil
	case map[string]any:
		for _, symbol := range []string{"$device", "$logic"} {
			if name, exists := v[symbol]; exists {
				label, ok := name.(string)
				if !ok || strings.TrimSpace(label) == "" || len(v) != 1 {
					return nil, fmt.Errorf("%s must be the only field and name a target", symbol)
				}
				ref, err := inv.lookup(strings.TrimPrefix(symbol, "$"), label)
				if err != nil {
					return nil, err
				}
				return map[string]any{"id": ref.ID, "name": ref.Name}, nil
			}
		}
		out := make(map[string]any, len(v))
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			child, err := inv.resolveValue(v[key])
			if err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
			out[key] = child
		}
		return out, nil
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			resolved, err := inv.resolveValue(child)
			if err != nil {
				return nil, err
			}
			out[i] = resolved
		}
		return out, nil
	default:
		return v, nil
	}
}
