package flow

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"math"
	"reflect"
	"strings"
	"testing"
)

func planDoc(t *testing.T, text string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestDiffPlanSemanticAndLayoutChanges(t *testing.T) {
	before := planDoc(t, `{
		"id":"server-a","name":"Before","enabled":true,"folder":"",
		"cards":{
			"a":{"type":"condition","id":"old","x":0,"y":0,"outputTrue":["z"],"outputError":[]},
			"z":{"type":"action","id":"off"},
			"b":{"type":"start","x":0,"y":0},
			"c":{"type":"trigger","id":"same","args":{},"inverted":false,"broken":true}
		}}`)
	after := planDoc(t, `{
		"id":"server-b","name":"After","enabled":false,"folder":null,
		"cards":{
			"d":{"type":"action","id":"heat"},
			"a":{"type":"condition","id":"new","x":0,"y":0,"outputTrue":["d"]},
			"c":{"type":"trigger","id":"same","uri":"server-only"},
			"b":{"type":"start","x":5,"y":0}
		}}`)
	got := DiffPlan(before, after)
	if !reflect.DeepEqual(got.Added, []string{"d"}) || !reflect.DeepEqual(got.Removed, []string{"z"}) {
		t.Fatalf("unexpected added or removed cards: %+v", got)
	}
	if !reflect.DeepEqual(got.LayoutChanged, []string{"b"}) {
		t.Fatalf("layout changes: %v", got.LayoutChanged)
	}
	if len(got.Fields) != 2 || got.Fields[0].Field != "enabled" || got.Fields[1].Field != "name" {
		t.Fatalf("unexpected top-level changes: %+v", got.Fields)
	}
	if len(got.Changed) != 1 || got.Changed[0].ID != "a" || len(got.Changed[0].Fields) != 2 ||
		got.Changed[0].Fields[0].Field != "id" || got.Changed[0].Fields[1].Field != "outputTrue" {
		t.Fatalf("unexpected semantic changes: %+v", got.Changed)
	}

	created := DiffPlan(nil, after)
	if !reflect.DeepEqual(created.Added, []string{"a", "b", "c", "d"}) || len(created.Removed) != 0 {
		t.Fatalf("unexpected creation diff: %+v", created)
	}
}

func TestRenderPlanSVGEscapesUntrustedTextAndIsDeterministic(t *testing.T) {
	doc := planDoc(t, `{
		"name":"<script>alert(1)</script> & Hall",
		"cards":{
			"entry":{"type":"start","x":-40,"y":-15,"outputSuccess":["decision"]},
			"decision":{"type":"condition","id":"homey:app:condition","x":200,"y":0,
				"args":{"plan":{"name":"& \"<image href='evil'/>"},"token":"sensitive-opaque-text"},
				"outputTrue":["action"],"outputFalse":["action"],"outputError":["action"]},
			"action":{"type":"action","id":"homey:app:apply_plan","x":650,"y":0},
			"note":{"type":"note","x":200,"y":100,"value":"<iframe></iframe>\u0001"}
		}
	}`)
	first, err := RenderPlanSVG(doc)
	if err != nil {
		t.Fatal(err)
	}
	second, err := RenderPlanSVG(doc)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("SVG is not deterministic: %v", err)
	}
	svg := string(first)
	for _, unwanted := range []string{"<script>", "<image ", "<iframe>", "sensitive-opaque-text"} {
		if strings.Contains(svg, unwanted) {
			t.Errorf("SVG contains unsafe or opaque text %q", unwanted)
		}
	}
	for _, expected := range []string{"&lt;script&gt;", "&amp;", "url(#arrow-true)", "url(#arrow-false)", "url(#arrow-error)", "apply plan"} {
		if !strings.Contains(svg, expected) {
			t.Errorf("SVG is missing %q", expected)
		}
	}
	decoder := xml.NewDecoder(bytes.NewReader(first))
	for {
		if _, err := decoder.Token(); err != nil {
			if !errors.Is(err, io.EOF) {
				t.Fatalf("malformed SVG: %v", err)
			}
			break
		}
	}
}

func TestRenderPlanSVGRejectsInvalidGeometryOrEdges(t *testing.T) {
	doc := planDoc(t, `{"name":"Hall","cards":{"entry":{"type":"start","x":0,"y":0}}}`)
	card := doc["cards"].(map[string]any)["entry"].(map[string]any)
	for _, bad := range []float64{math.Inf(1), math.NaN(), planMaxCoord + 1} {
		card["x"] = bad
		if _, err := RenderPlanSVG(doc); err == nil {
			t.Fatalf("accepted coordinate %v", bad)
		}
	}
	card["x"] = float64(0)
	card["outputSuccess"] = []any{"missing"}
	if _, err := RenderPlanSVG(doc); err == nil {
		t.Fatal("accepted invalid edge")
	}
}
