package flow

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
)

// PlanFieldChange is a before/after comparison of one field in a proposed flow.
type PlanFieldChange struct {
	Field  string `json:"field"`
	Before any    `json:"before"`
	After  any    `json:"after"`
}

// PlanCardChange identifies the changes to a card with a stable canvas key.
type PlanCardChange struct {
	ID     string            `json:"id"`
	Fields []PlanFieldChange `json:"fields"`
}

// PlanDiff separates graph changes from cards that only changed geometry.
type PlanDiff struct {
	Fields        []PlanFieldChange `json:"fields"`
	Added         []string          `json:"added"`
	Removed       []string          `json:"removed"`
	Changed       []PlanCardChange  `json:"changed"`
	LayoutChanged []string          `json:"layoutChanged"`
}

var planGeometryFields = []string{"x", "y", "width", "height"}

// DiffPlan compares two complete graphs. Pass nil for before to preview creation.
// It ignores server bookkeeping and treats absent and empty connection lists alike.
func DiffPlan(before, after map[string]any) PlanDiff {
	diff := PlanDiff{
		Fields: []PlanFieldChange{}, Added: []string{}, Removed: []string{},
		Changed: []PlanCardChange{}, LayoutChanged: []string{},
	}
	for _, key := range []string{"enabled", "folder", "name"} {
		old, newValue := before[key], after[key]
		if key == "folder" {
			if old == "" {
				old = nil
			}
			if newValue == "" {
				newValue = nil
			}
		}
		if !reflect.DeepEqual(old, newValue) {
			diff.Fields = append(diff.Fields, PlanFieldChange{Field: key, Before: old, After: newValue})
		}
	}

	oldCards, _ := objectAt(before, "cards")
	newCards, _ := objectAt(after, "cards")
	for _, id := range planSortedKeys(oldCards, newCards) {
		beforeCard, existed := oldCards[id]
		afterCard, exists := newCards[id]
		switch {
		case !existed:
			diff.Added = append(diff.Added, id)
		case !exists:
			diff.Removed = append(diff.Removed, id)
		default:
			old, _ := beforeCard.(map[string]any)
			current, _ := afterCard.(map[string]any)
			for _, key := range planGeometryFields {
				if !reflect.DeepEqual(old[key], current[key]) {
					diff.LayoutChanged = append(diff.LayoutChanged, id)
					break
				}
			}

			change := PlanCardChange{ID: id, Fields: []PlanFieldChange{}}
			for _, key := range planSortedKeys(old, current) {
				if !planDiffCardField(key) {
					continue
				}
				a, b := planNormalizeCardField(key, old[key]), planNormalizeCardField(key, current[key])
				if !reflect.DeepEqual(a, b) {
					change.Fields = append(change.Fields, PlanFieldChange{Field: key, Before: a, After: b})
				}
			}
			if len(change.Fields) != 0 {
				diff.Changed = append(diff.Changed, change)
			}
		}
	}
	return diff
}

func planDiffCardField(key string) bool {
	switch key {
	case "x", "y", "width", "height", "broken", "editable", "runnable", "triggerable", "uri", "uriObj":
		return false
	default:
		return true
	}
}

func planNormalizeCardField(key string, value any) any {
	switch key {
	case "input", "outputSuccess", "outputTrue", "outputFalse", "outputError":
		if values, ok := stringArray(value); ok {
			if len(values) == 0 {
				return nil
			}
			return values
		}
	case "args":
		if object, ok := value.(map[string]any); ok && len(object) == 0 {
			return nil
		}
	case "droptoken":
		if value == "" {
			return nil
		}
	case "inverted":
		if value == false {
			return nil
		}
	}
	return value
}

func planSortedKeys(groups ...map[string]any) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, group := range groups {
		for key := range group {
			if !seen[key] {
				out = append(out, key)
				seen[key] = true
			}
		}
	}
	sort.Strings(out)
	return out
}

const (
	planMaxCards = 2000
	planMaxEdges = 16000
	planMaxCoord = 100000.0
	planMargin   = 38.0
)

type planSVGCard struct {
	rect Rect
	kind string
	body map[string]any
}

type planSVGOutput struct {
	key, color, label string
	marker            string
}

var planSVGOutputs = []planSVGOutput{
	{key: "outputSuccess", color: "#a9b7d0", label: "success", marker: "arrow-success"},
	{key: "outputTrue", color: "#68dbab", label: "true", marker: "arrow-true"},
	{key: "outputFalse", color: "#ffbb75", label: "false", marker: "arrow-false"},
	{key: "outputError", color: "#ff8996", label: "error", marker: "arrow-error"},
}

// RenderPlanSVG renders a complete Advanced Flow graph as safe, standalone SVG.
// Geometry and edge counts are bounded; all user-controlled display text is
// XML-escaped and never used as SVG markup, CSS, URLs or element IDs.
func RenderPlanSVG(document map[string]any) ([]byte, error) {
	body, ok := objectAt(document, "cards")
	if !ok {
		return nil, fmt.Errorf("cannot render SVG: preview requires an Advanced Flow cards object")
	}
	if len(body) > planMaxCards {
		return nil, fmt.Errorf("cannot render SVG: preview has too many cards (maximum %d)", planMaxCards)
	}
	ids := planSortedKeys(body)
	cards := make(map[string]planSVGCard, len(body))
	minX, minY := 0.0, 0.0
	maxX, maxY := 350.0, 130.0
	for i, id := range ids {
		card, ok := body[id].(map[string]any)
		kind, _ := card["type"].(string)
		if !ok || !advancedCardTypes[kind] {
			return nil, fmt.Errorf("cannot render SVG: card %q has an unknown type", id)
		}
		r, ok := cardRect(card)
		if !ok || !planFiniteWithin(r.X, planMaxCoord) || !planFiniteWithin(r.Y, planMaxCoord) ||
			math.IsNaN(r.W) || math.IsInf(r.W, 0) || math.IsNaN(r.H) || math.IsInf(r.H, 0) {
			return nil, fmt.Errorf("cannot render SVG: card %q has invalid or out-of-range geometry", id)
		}
		r.W = math.Max(90, math.Min(720, r.W))
		r.H = math.Max(50, math.Min(420, r.H))
		cards[id] = planSVGCard{rect: r, kind: kind, body: card}
		if i == 0 {
			minX, minY, maxX, maxY = r.X, r.Y, r.X+r.W, r.Y+r.H
		} else {
			minX, minY = math.Min(minX, r.X), math.Min(minY, r.Y)
			maxX, maxY = math.Max(maxX, r.X+r.W), math.Max(maxY, r.Y+r.H)
		}
	}
	width, height := math.Max(350, maxX-minX+2*planMargin), maxY-minY+2*planMargin+60

	name, _ := document["name"].(string)
	if name == "" {
		name = "Advanced Flow preview"
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, "<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 %.2f %.2f\" role=\"img\" aria-labelledby=\"plan-title\">\n", width, height)
	fmt.Fprint(&b, `<title id="plan-title">`)
	planSVGText(&b, name, 240)
	fmt.Fprintln(&b, "</title>")
	fmt.Fprintln(&b, "<defs>")
	for _, output := range planSVGOutputs {
		fmt.Fprintf(&b, `<marker id="%s" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse"><path d="M 0 0 L 10 5 L 0 10 z" fill="%s"/></marker>`+"\n", output.marker, output.color)
	}
	fmt.Fprintln(&b, "</defs>")
	fmt.Fprintf(&b, `<rect width="%.2f" height="%.2f" rx="14" fill="#131825"/>`+"\n", width, height)
	fmt.Fprint(&b, `<g font-family="system-ui, sans-serif" fill="#edf1fa"><text x="22" y="32" font-size="20" font-weight="700">`)
	planSVGText(&b, name, int(math.Max(16, (width-45)/12)))
	fmt.Fprintln(&b, "</text>")
	fmt.Fprintln(&b, `<text x="22" y="53" fill="#a9b7d0" font-size="12">Advanced Flow preview · colored output branches</text>`)
	fmt.Fprintln(&b, "</g>")
	translate := func(r Rect) Rect {
		r.X += planMargin - minX
		r.Y += planMargin + 60 - minY
		return r
	}
	edges := 0
	for _, id := range ids {
		source := cards[id]
		src := translate(source.rect)
		for port, output := range planSVGOutputs {
			targets, _ := stringArray(source.body[output.key])
			for _, target := range targets {
				edges++
				if edges > planMaxEdges {
					return nil, fmt.Errorf("cannot render SVG: preview has too many connections (maximum %d)", planMaxEdges)
				}
				dest, ok := cards[target]
				if !ok {
					return nil, fmt.Errorf("cannot render SVG: connection from %q points to missing card %q", id, target)
				}
				dst := translate(dest.rect)
				y1 := src.Y + src.H/2 + float64(port*6-6)
				y2 := dst.Y + dst.H/2
				x1, x2 := src.X+src.W, dst.X-2
				if target == id {
					// Keep loops visible above the card without clipping the canvas.
					y2 = dst.Y + 11
				}
				bend := math.Min(30, math.Max(17, math.Abs(x2-x1)/3))
				fmt.Fprintf(&b, `<path d="M %.2f %.2f C %.2f %.2f, %.2f %.2f, %.2f %.2f" fill="none" stroke="%s" stroke-width="2" marker-end="url(#%s)"><title>%s</title></path>`+"\n",
					x1, y1, x1+bend, y1, x2-bend, y2, x2, y2, output.color, output.marker, output.label)
			}
		}
	}
	for _, id := range ids {
		card := cards[id]
		drawPlanSVGCard(&b, translate(card.rect), card)
	}
	fmt.Fprintln(&b, "</svg>")
	return b.Bytes(), nil
}

func planFiniteWithin(n, bound float64) bool {
	return !math.IsNaN(n) && !math.IsInf(n, 0) && math.Abs(n) <= bound
}

func drawPlanSVGCard(b *bytes.Buffer, r Rect, card planSVGCard) {
	accent := "#8ca4f9"
	switch card.kind {
	case "trigger", "start":
		accent = "#79c4ff"
	case "condition":
		accent = "#eabf7c"
	case "action":
		accent = "#6edbb4"
	case "note":
		accent = "#d7a9ff"
	}

	id, _ := card.body["id"].(string)
	note, _ := card.body["value"].(string)
	label, detail := card.kind, ""
	switch {
	case card.kind == "note":
		detail = strings.Join(strings.Fields(note), " ")
	case id != "":
		tail := id
		if i := strings.LastIndexByte(id, ':'); i != -1 {
			tail = id[i+1:]
		}
		label += " · " + strings.ReplaceAll(tail, "_", " ")
		detail = planArgumentSummary(card.body["args"])
	}
	fmt.Fprintf(b, `<g font-family="system-ui, sans-serif"><rect x="%.2f" y="%.2f" width="%.2f" height="%.2f" rx="10" fill="#20283a" stroke="%s" stroke-width="1.5"/>`+"\n", r.X, r.Y, r.W, r.H, accent)
	fmt.Fprint(b, "<title>")
	planSVGText(b, strings.TrimSpace(strings.Join([]string{card.kind, id, detail}, " ")), 380)
	fmt.Fprintln(b, "</title>")
	fmt.Fprintf(b, `<text x="%.2f" y="%.2f" fill="%s" font-size="14" font-weight="700">`, r.X+11, r.Y+20, accent)
	planSVGText(b, label, int((r.W-22)/8.5))
	fmt.Fprintln(b, "</text>")
	if detail != "" {
		fmt.Fprintf(b, `<text x="%.2f" y="%.2f" fill="#d7dfef" font-size="13">`, r.X+11, r.Y+39)
		planSVGText(b, detail, int((r.W-22)/8))
		fmt.Fprintln(b, "</text>")
	}
	fmt.Fprintln(b, "</g>")
}

func planArgumentSummary(raw any) string {
	args, _ := raw.(map[string]any)
	var parts []string
	for _, key := range planSortedKeys(args) {
		switch v := args[key].(type) {
		case map[string]any:
			// Card selectors carry friendly names; avoid dumping arbitrary
			// text arguments or tokens into a potentially shareable image.
			if name, _ := v["name"].(string); name != "" {
				parts = append(parts, key+": "+name)
			}
		case bool, float64:
			parts = append(parts, fmt.Sprintf("%s: %v", key, v))
		}
		if len(parts) >= 3 {
			break
		}
	}
	return strings.Join(parts, " · ")
}

func planSVGText(b *bytes.Buffer, text string, limit int) {
	runes := []rune(text)
	if len(runes) > limit && limit > 0 {
		text = string(runes[:limit-1]) + "…"
	}
	// bytes.Buffer never returns a write error. EscapeText also sanitizes XML
	// control characters, keeping the preview parseable for hostile labels.
	_ = xml.EscapeText(b, []byte(text))
}
