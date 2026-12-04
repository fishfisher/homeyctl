package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	flowvalidation "github.com/fishfisher/homeyctl/internal/flow"
	"github.com/spf13/cobra"
)

func readPlanJSON(path string, dest any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, dest); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	return nil
}

func readPlanScenarios(path string) ([]flowvalidation.PlanScenario, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var scenarios []flowvalidation.PlanScenario
	if err := decoder.Decode(&scenarios); err != nil {
		return nil, fmt.Errorf("decode scenarios: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("scenario file must contain one JSON array")
	}
	return scenarios, nil
}

func writeNewPrivateFile(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

var flowsPlanCmd = &cobra.Command{
	Use:   "plan <advanced-flow.json>",
	Short: "Resolve, validate, diff and preview an Advanced Flow without saving it",
	Long: `Compiles an Advanced Flow to a disabled draft. Use --inventory for an offline
snapshot of names, or --online for live read-only reference validation. Optionally
diff against a local baseline, render an SVG, and assert offline scenarios.
This command never creates a folder, a Flow, or a Logic variable on Homey.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		input, err := readFlowDocument(args[0])
		if err != nil {
			return err
		}
		online, _ := cmd.Flags().GetBool("online")
		inventoryFile, _ := cmd.Flags().GetString("inventory")
		if online && inventoryFile != "" {
			return fmt.Errorf("use --online or --inventory, not both")
		}
		inv := flowvalidation.PlanInventory{}
		var catalog *flowvalidation.Catalog
		if online {
			raw, err := apiClient.GetDevices()
			if err != nil {
				return fmt.Errorf("read inventory: %w", err)
			}
			if err := json.Unmarshal(raw, &inv.Devices); err != nil || inv.Devices == nil {
				return fmt.Errorf("expected a device object from Homey inventory")
			}
			catalog, err = loadFlowCatalog()
			if err != nil {
				return err
			}
			inv.Variables = map[string]flowvalidation.PlanReference{}
			for id, v := range catalog.Variables {
				inv.Variables[id] = flowvalidation.PlanReference{ID: v.ID, Name: v.Name}
			}
		} else if inventoryFile != "" {
			if err := readPlanJSON(inventoryFile, &inv); err != nil {
				return err
			}
		}
		if err := flowvalidation.ResolvePlanReferences(input, inv); err != nil {
			return err
		}
		// Remove read-only metadata; the generated document is a fresh draft.
		document := flowvalidation.MergeUpdate(nil, input, true)
		document["enabled"] = false
		arrange, _ := cmd.Flags().GetBool("layout")
		if arrange {
			flowvalidation.Layout(document)
		}
		report := flowvalidation.Validate(document, true)
		if catalog != nil {
			catalog.Validate(document, &report)
		}
		if err := requireValidFlow(report); err != nil {
			return err
		}
		var before map[string]any
		against, _ := cmd.Flags().GetString("against")
		if against != "" {
			before, err = readFlowDocument(against)
			if err != nil {
				return err
			}
			if _, ok := before["cards"].(map[string]any); !ok {
				return fmt.Errorf("baseline must be an Advanced Flow")
			}
		}
		var results []flowvalidation.PlanScenarioResult
		scenariosFile, _ := cmd.Flags().GetString("scenarios")
		if scenariosFile != "" {
			scenarios, err := readPlanScenarios(scenariosFile)
			if err != nil {
				return err
			}
			if len(scenarios) == 0 {
				return fmt.Errorf("provide at least one scenario")
			}
			results, err = flowvalidation.SimulatePlan(document, scenarios)
			if err != nil {
				return err
			}
		}
		svgPath, _ := cmd.Flags().GetString("svg")
		outPath, _ := cmd.Flags().GetString("out")
		if svgPath != "" && outPath != "" && filepath.Clean(svgPath) == filepath.Clean(outPath) {
			return fmt.Errorf("--svg and --out must use different files")
		}
		var svg, resolved []byte
		if svgPath != "" {
			svg, err = flowvalidation.RenderPlanSVG(document)
			if err != nil {
				return err
			}
		}
		if outPath != "" {
			resolved, err = json.MarshalIndent(document, "", "  ")
			if err != nil {
				return err
			}
		}
		for _, path := range []string{svgPath, outPath} {
			if path == "" {
				continue
			}
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				if err != nil {
					return err
				}
				return fmt.Errorf("output file already exists: %s", path)
			}
		}
		if svgPath != "" {
			if err := writeNewPrivateFile(svgPath, svg); err != nil {
				return err
			}
		}
		if outPath != "" {
			if err := writeNewPrivateFile(outPath, append(resolved, '\n')); err != nil {
				return err
			}
		}
		diff := flowvalidation.DiffPlan(before, document)
		if isJSON() {
			return printJSONValue(map[string]any{
				"homeyWrites": false, "online": online, "document": document,
				"diff": diff, "validation": report, "scenarios": results,
			})
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Disabled draft: %s\nNo changes sent to Homey.\n", document["name"])
		fmt.Fprintf(cmd.OutOrStdout(), "Cards: %d added, %d changed, %d removed, %d moved\n", len(diff.Added), len(diff.Changed), len(diff.Removed), len(diff.LayoutChanged))
		for _, field := range diff.Fields {
			fmt.Fprintf(cmd.OutOrStdout(), "  %s: %v → %v\n", field.Field, field.Before, field.After)
		}
		for _, added := range diff.Added {
			fmt.Fprintf(cmd.OutOrStdout(), "  + %s\n", added)
		}
		for _, changed := range diff.Changed {
			fmt.Fprintf(cmd.OutOrStdout(), "  ~ %s", changed.ID)
			for _, field := range changed.Fields {
				fmt.Fprintf(cmd.OutOrStdout(), " %s", field.Field)
			}
			fmt.Fprintln(cmd.OutOrStdout())
		}
		for _, removed := range diff.Removed {
			fmt.Fprintf(cmd.OutOrStdout(), "  - %s\n", removed)
		}
		for _, result := range results {
			fmt.Fprintf(cmd.OutOrStdout(), "  Scenario %s: %d actions selected (not run)\n", result.Name, len(result.Actions))
			for _, blocked := range result.BlockedAll {
				fmt.Fprintf(cmd.OutOrStdout(), "    ALL still waiting: %s\n", blocked)
			}
		}
		for _, path := range []string{svgPath, outPath} {
			if path != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "Wrote %s\n", path)
			}
		}
		return nil
	},
}

func init() {
	flowsCmd.AddCommand(flowsPlanCmd)
	flowsPlanCmd.Flags().String("inventory", "", "Offline JSON with devices and variables keyed by ID")
	flowsPlanCmd.Flags().Bool("online", false, "Read live inventory and check installed cards and Logic references")
	flowsPlanCmd.Flags().String("against", "", "Local previous Advanced Flow JSON for diff")
	flowsPlanCmd.Flags().String("svg", "", "Write preview to a new SVG file")
	flowsPlanCmd.Flags().String("out", "", "Write resolved disabled Flow document to a new JSON file")
	flowsPlanCmd.Flags().Bool("layout", false, "Lay out cards in the preview and resolved document")
	flowsPlanCmd.Flags().String("scenarios", "", "Assert offline scenario inputs from a JSON file")
}
