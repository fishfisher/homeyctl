package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlanOfflineExample(t *testing.T) {
	flags := []string{"inventory", "scenarios", "svg", "out"}
	t.Cleanup(func() {
		for _, f := range flags {
			_ = flowsPlanCmd.Flags().Set(f, "")
		}
		flowsPlanCmd.SetOut(nil)
	})
	temp := t.TempDir()
	out, svg := filepath.Join(temp, "resolved.json"), filepath.Join(temp, "preview.svg")
	_ = flowsPlanCmd.Flags().Set("inventory", "../docs/examples/floor-heating-inventory.json")
	_ = flowsPlanCmd.Flags().Set("scenarios", "../docs/examples/floor-heating-scenarios.json")
	_ = flowsPlanCmd.Flags().Set("svg", svg)
	_ = flowsPlanCmd.Flags().Set("out", out)
	flowFile := "../docs/examples/floor-heating-flow.plan.json"
	var stdout bytes.Buffer
	flowsPlanCmd.SetOut(&stdout)
	if err := flowsPlanCmd.RunE(flowsPlanCmd, []string{flowFile}); err != nil {
		t.Fatal(err)
	}
	if text := stdout.String(); !strings.Contains(text, "holiday stays in charge: 0 actions selected") || !strings.Contains(text, "No changes sent to Homey.") {
		t.Fatalf("unexpected preview: %s", text)
	}
	got, err := os.ReadFile(out)
	if err != nil || !bytes.Contains(got, []byte(`"enabled": false`)) || bytes.Contains(got, []byte("{{device:")) {
		t.Fatalf("unexpected resolved output %s: %v", got, err)
	}
	image, err := os.ReadFile(svg)
	if err != nil || !bytes.Contains(image, []byte("<svg")) {
		t.Fatalf("missing SVG output: %v", err)
	}
	if err := flowsPlanCmd.RunE(flowsPlanCmd, []string{flowFile}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected a refusal to overwrite, got %v", err)
	}
}

func TestExplicitLocalKeyNeverFallsBack(t *testing.T) {
	t.Setenv("HOMEY_LOCAL_ADDRESS", "http://homey.local")
	t.Setenv("HOMEY_LOCAL_TOKEN", "")
	t.Setenv("HOMEY_CLOUD_TOKEN", "unused")
	t.Setenv("HOMEY_TOKEN", "unused")
	if _, err := loadExplicitLocalKey(); err == nil {
		t.Fatal("accepted a missing explicit local token")
	}
	t.Setenv("HOMEY_LOCAL_TOKEN", "only-this-key")
	selected, err := loadExplicitLocalKey()
	if err != nil || selected.EffectiveToken() != "only-this-key" || selected.EffectiveMode() != "local" || selected.Cloud.Token != "" {
		t.Fatal("local key selection was not isolated")
	}
}

func TestAccessCheckDoesNotInferWrite(t *testing.T) {
	if result := reportFlowWriteScope([]string{"homey.flow.readonly"}, nil); result.Status != "scope_missing" {
		t.Fatal("read-only Flow scope was treated as write permission")
	}
	if result := reportFlowWriteScope(nil, nil); result.Status != "unknown" {
		t.Fatal("unreported scope was treated as confirmed")
	}
	if result := reportFlowWriteScope([]string{"homey.flow"}, nil); result.Status != "scope_reported" {
		t.Fatal("write scope was not reported")
	}
}
