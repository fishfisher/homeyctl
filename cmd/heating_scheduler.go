package cmd

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
)

var heatingDraftID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

var heatingCmd = &cobra.Command{
	Use: "heating", Short: "Inspect and stage plans in Homey Heating Scheduler",
	Long: "Uses the protected app API of Heating Scheduler (app.mskg.homey-heating), verified against the published 2.0.7 contract. Does not change Homey's global heating mode or thermostat setpoints.",
}

var heatingListCmd = &cobra.Command{
	Use: "list", Short: "Read Heating Scheduler plans", Args: cobra.NoArgs,
	RunE: func(_ *cobra.Command, _ []string) error {
		plans, err := readHeatingPlans()
		if err != nil {
			return err
		}
		return printJSONValue(plans)
	},
}

var heatingGetCmd = &cobra.Command{
	Use: "get <plan-id>", Short: "Read one full Heating Scheduler plan", Args: cobra.ExactArgs(1),
	RunE: func(_ *cobra.Command, args []string) error {
		raw, err := apiClient.GetHeatingPlan(args[0])
		if err != nil {
			return heatingAPIError("get plan", err)
		}
		var plan map[string]any
		if err := json.Unmarshal(raw, &plan); err != nil || plan["id"] != args[0] {
			return fmt.Errorf("requested plan ID was not returned by Heating Scheduler")
		}
		return printJSONValue(plan)
	},
}

func heatingAPIError(operation string, err error) error {
	return fmt.Errorf("could not %s in Heating Scheduler: %w (use an authorized key for the app API; the Flow and generic app-settings permissions are separate)", operation, err)
}

func readHeatingPlans() ([]map[string]any, error) {
	raw, err := apiClient.GetHeatingPlans()
	if err != nil {
		return nil, heatingAPIError("list plans", err)
	}
	var plans []map[string]any
	if err := json.Unmarshal(raw, &plans); err != nil || plans == nil {
		return nil, fmt.Errorf("expected a plan array from the Heating Scheduler app API")
	}
	for _, p := range plans {
		if id, _ := p["id"].(string); id == "" {
			return nil, fmt.Errorf("plan returned by Heating Scheduler has no ID")
		}
	}
	return plans, nil
}

func validateHeatingDraft(plan map[string]any) error {
	for key := range plan {
		switch key {
		case "id", "name", "description", "enabled", "devices", "zones", "schedule", "overrides":
		default:
			return fmt.Errorf("unsupported field %q in a disabled draft", key)
		}
	}
	if v, ok := plan["description"]; ok {
		if _, ok := v.(string); !ok {
			return fmt.Errorf("description must be a string")
		}
	}
	if raw := plan["overrides"]; raw != nil {
		overrides, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("overrides must be an object or null")
		}
		for key, value := range overrides {
			switch key {
			case "DayAtHome", "DayAway", "Sleep", "Holiday", "OutOfSeason":
			default:
				return fmt.Errorf("unsupported heating override %q", key)
			}
			override, _ := value.(map[string]any)
			temp, ok := override["targetTemperature"].(float64)
			if len(override) != 1 || !ok || math.IsInf(temp, 0) || math.IsNaN(temp) {
				return fmt.Errorf("override %q needs a numeric targetTemperature", key)
			}
		}
	}
	id, _ := plan["id"].(string)
	name, _ := plan["name"].(string)
	if !heatingDraftID.MatchString(id) || strings.TrimSpace(name) == "" {
		return fmt.Errorf("provide a stable lowercase UUID as id, and a non-empty name")
	}
	if enabled, ok := plan["enabled"].(bool); !ok || enabled {
		return fmt.Errorf("draft requires explicit enabled: false")
	}
	devices, _ := plan["devices"].([]any)
	zones, hasZones := plan["zones"].([]any)
	if len(devices) != 1 || !hasZones || len(zones) != 0 {
		return fmt.Errorf("draft must target exactly one device and specify zones: []")
	}
	device, _ := devices[0].(string)
	if !heatingDraftID.MatchString(device) {
		return fmt.Errorf("device ID must be a lowercase UUID")
	}
	schedule, _ := plan["schedule"].([]any)
	if len(schedule) == 0 {
		return fmt.Errorf("provide a non-empty schedule")
	}
	seen := map[[3]float64]bool{}
	for i, item := range schedule {
		point, _ := item.(map[string]any)
		day, dayOK := point["day"].(float64)
		hour, hourOK := point["hour"].(float64)
		minute, minuteOK := point["minute"].(float64)
		temp, tempOK := point["targetTemperature"].(float64)
		if len(point) != 4 || !dayOK || !hourOK || !minuteOK || !tempOK || day < 0 || day > 6 ||
			hour < 0 || hour > 23 || minute < 0 || minute > 59 || day != math.Trunc(day) ||
			hour != math.Trunc(hour) || minute != math.Trunc(minute) || math.IsNaN(temp) || math.IsInf(temp, 0) {
			return fmt.Errorf("schedule[%d] needs valid day, hour, minute and targetTemperature", i)
		}
		key := [3]float64{day, hour, minute}
		if seen[key] {
			return fmt.Errorf("schedule[%d] duplicates an existing day and time", i)
		}
		seen[key] = true
	}
	return nil
}

func heatingDraftMatches(actual, expected map[string]any) bool {
	if !containsJSON(actual, expected) {
		return false
	}
	// Extra overrides or setpoint properties can change behavior. Verify them
	// exactly; allow the app to normalize an empty override object to null.
	actualOverrides, _ := actual["overrides"].(map[string]any)
	expectedOverrides, _ := expected["overrides"].(map[string]any)
	overridesOK := reflect.DeepEqual(actualOverrides, expectedOverrides) ||
		len(actualOverrides) == 0 && len(expectedOverrides) == 0
	return overridesOK && reflect.DeepEqual(actual["schedule"], expected["schedule"]) &&
		actual["thermostatMode"] == nil
}

func findHeatingDraft(plans []map[string]any, draft map[string]any) (bool, error) {
	id := draft["id"].(string)
	name := strings.TrimSpace(draft["name"].(string))
	found := false
	for _, p := range plans {
		if p["id"] == id {
			if found || !heatingDraftMatches(p, draft) {
				return false, fmt.Errorf("plan %s already exists with different or duplicate data; refusing to overwrite it", id)
			}
			found = true
		} else if other, _ := p["name"].(string); strings.EqualFold(strings.TrimSpace(other), name) {
			return false, fmt.Errorf("a different plan already has the name %q", name)
		}
	}
	return found, nil
}

var backupHeatingPlans = saveBackup

var heatingDraftCmd = &cobra.Command{
	Use: "draft <plan.json>", Short: "Preview or create an inactive one-thermostat plan",
	Long: `Reads this Homey's plans and validates the selected thermostat. No writes unless
--apply is provided. Use a stable UUID and a full app-native plan document (see
heating get). Existing plans are never overwritten or activated by this command.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		draft, err := readFlowDocument(args[0])
		if err != nil {
			return err
		}
		if err := validateHeatingDraft(draft); err != nil {
			return err
		}
		plans, err := readHeatingPlans()
		if err != nil {
			return err
		}
		found, err := findHeatingDraft(plans, draft)
		if err != nil {
			return err
		}
		id := draft["id"].(string)
		deviceID := draft["devices"].([]any)[0].(string)
		device, err := apiClient.GetDevice(deviceID)
		if err != nil {
			return fmt.Errorf("verify target thermostat: %w", err)
		}
		if err := verifyHeatingDevice(device, deviceID, draft); err != nil {
			return err
		}
		apply, _ := cmd.Flags().GetBool("apply")
		if found || !apply {
			return printJSONValue(map[string]any{"dryRun": !apply, "alreadyExists": found, "plan": draft})
		}
		before, err := json.Marshal(plans)
		if err != nil {
			return err
		}
		if _, err := backupHeatingPlans("heating-plans-before-"+id, before); err != nil {
			return fmt.Errorf("backup before draft: %w", err)
		}
		writeErr := apiClient.PutHeatingPlan(id, draft)
		raw, readErr := apiClient.GetHeatingPlan(id)
		var actual map[string]any
		if readErr == nil && json.Unmarshal(raw, &actual) == nil && heatingDraftMatches(actual, draft) {
			return printJSONValue(map[string]any{"created": true, "verified": true, "plan": actual})
		}
		if writeErr != nil {
			return heatingAPIError("write not verified; inspect plan "+id+" before retrying", writeErr)
		}
		return fmt.Errorf("draft %s write was not verified; inspect the plan and its target before retrying", id)
	},
}

func verifyHeatingDevice(raw json.RawMessage, id string, draft map[string]any) error {
	var device struct {
		ID              string   `json:"id"`
		Capabilities    []string `json:"capabilities"`
		CapabilitiesObj map[string]struct {
			Min     *float64 `json:"min"`
			Max     *float64 `json:"max"`
			Setable *bool    `json:"setable"`
		} `json:"capabilitiesObj"`
	}
	if err := json.Unmarshal(raw, &device); err != nil || device.ID != id {
		return fmt.Errorf("requested thermostat was not returned by Homey")
	}
	for _, cap := range device.Capabilities {
		if cap == "target_temperature" {
			meta := device.CapabilitiesObj[cap]
			if meta.Setable != nil && !*meta.Setable {
				return fmt.Errorf("target thermostat does not support writing target_temperature")
			}
			check := func(v float64) error {
				if (meta.Min != nil && v < *meta.Min) || (meta.Max != nil && v > *meta.Max) {
					return fmt.Errorf("temperature %.2f is outside target thermostat's supported range", v)
				}
				return nil
			}
			for _, point := range draft["schedule"].([]any) {
				if err := check(point.(map[string]any)["targetTemperature"].(float64)); err != nil {
					return err
				}
			}
			overrides, _ := draft["overrides"].(map[string]any)
			for _, override := range overrides {
				if err := check(override.(map[string]any)["targetTemperature"].(float64)); err != nil {
					return err
				}
			}
			return nil
		}
	}
	return fmt.Errorf("target device has no target_temperature capability")
}

func init() {
	rootCmd.AddCommand(heatingCmd)
	heatingCmd.AddCommand(heatingListCmd, heatingGetCmd, heatingDraftCmd)
	heatingDraftCmd.Flags().Bool("apply", false, "Create the disabled plan after validation and backup")
}
