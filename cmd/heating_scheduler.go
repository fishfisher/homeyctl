package cmd

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

var (
	heatingDraftID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	heatingPlanID  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
)

// heatingModes are the app's operation modes, indexed by their number. The
// names double as the keys of a plan's overrides.
var heatingModes = []string{"Automatic", "DayAtHome", "DayAway", "Sleep", "Holiday", "OutOfSeason"}

var heatingCmd = &cobra.Command{
	Use: "heating", Short: "Inspect and manage Homey Heating Scheduler",
	Long: `Uses the app API of Heating Scheduler (app.mskg.homey-heating), checked against
version 2.0.7 (github.com/mskg/homey-heating, src/api).

A plan targets zones or devices and holds a weekly schedule. While the global
mode is not Automatic, a plan with an override for that mode uses the
override's temperature instead of its schedule. When several enabled plans
target the same thermostat, the app's conflict policy picks one (by default
the highest temperature).

Plans:    list, get, draft, update, enable, disable, delete, reset, restore
Runtime:  mode, schedule, zones, devices, settings

Every write backs up the affected state first and reads the result back.`,
}

var heatingListCmd = &cobra.Command{
	Use: "list", Short: "List plans with their targets and overrides", Args: cobra.NoArgs,
	RunE: func(_ *cobra.Command, _ []string) error {
		plans, err := readHeatingPlans()
		if err != nil {
			return err
		}
		if isJSON() {
			return printJSONValue(plans)
		}
		inv, _ := readHeatingInventory() // names are a convenience; IDs show without them
		sort.SliceStable(plans, func(i, j int) bool { return fmt.Sprint(plans[i]["name"]) < fmt.Sprint(plans[j]["name"]) })
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tENABLED\tTARGETS\tOVERRIDES\tID")
		for _, p := range plans {
			fmt.Fprintf(w, "%v\t%v\t%s\t%s\t%v\n", p["name"], p["enabled"] == true,
				strings.Join(inv.targetNames(p), ", "), overrideSummary(p), p["id"])
		}
		return w.Flush()
	},
}

var heatingGetCmd = &cobra.Command{
	Use: "get <plan>", Short: "Read one full plan (by ID or exact name)", Args: cobra.ExactArgs(1),
	RunE: func(_ *cobra.Command, args []string) error {
		plans, err := readHeatingPlans()
		if err != nil {
			return err
		}
		p, err := findHeatingPlan(plans, args[0])
		if err != nil {
			return err
		}
		plan, err := readHeatingPlan(p["id"].(string))
		if err != nil {
			return err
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

func readHeatingPlan(id string) (map[string]any, error) {
	raw, err := apiClient.GetHeatingPlan(id)
	if err != nil {
		return nil, heatingAPIError("get plan", err)
	}
	var plan map[string]any
	if err := json.Unmarshal(raw, &plan); err != nil || plan["id"] != id {
		return nil, fmt.Errorf("requested plan ID was not returned by Heating Scheduler")
	}
	return plan, nil
}

// findHeatingPlan matches an exact ID first, then a unique name ignoring case.
func findHeatingPlan(plans []map[string]any, nameOrID string) (map[string]any, error) {
	for _, p := range plans {
		if p["id"] == nameOrID {
			return p, nil
		}
	}
	var match map[string]any
	for _, p := range plans {
		if name, _ := p["name"].(string); strings.EqualFold(strings.TrimSpace(name), strings.TrimSpace(nameOrID)) {
			if match != nil {
				return nil, fmt.Errorf("several plans are named %q; use the plan ID", nameOrID)
			}
			match = p
		}
	}
	if match == nil {
		return nil, fmt.Errorf("no Heating Scheduler plan has the ID or name %q", nameOrID)
	}
	return match, nil
}

func stringList(value any) []string {
	list, _ := value.([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func overrideSummary(plan map[string]any) string {
	overrides, _ := plan["overrides"].(map[string]any)
	var parts []string
	for _, mode := range heatingModes[1:] {
		if o, ok := overrides[mode].(map[string]any); ok {
			parts = append(parts, fmt.Sprintf("%s %v°", mode, o["targetTemperature"]))
		}
	}
	return strings.Join(parts, ", ")
}

// validateHeatingPlan checks a complete plan document. A draft must be a new,
// disabled plan with a stable UUID, a schedule and at least one target.
func validateHeatingPlan(plan map[string]any, draft bool) error {
	for key, value := range plan {
		switch key {
		case "id", "name", "description", "enabled", "devices", "zones", "schedule", "overrides":
		case "thermostatMode":
			if draft {
				return fmt.Errorf("a draft cannot set thermostatMode")
			}
			if m, ok := value.(float64); value != nil && (!ok || m != 0 && m != 6 && m != 7) {
				return fmt.Errorf("thermostatMode must be 0 (automatic), 6 (override day), 7 (full manual) or null")
			}
		default:
			return fmt.Errorf("unsupported plan field %q", key)
		}
	}
	if v, ok := plan["description"]; ok && v != nil {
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
			if !slices.Contains(heatingModes[1:], key) {
				return fmt.Errorf("unsupported heating override %q (use %s)", key, strings.Join(heatingModes[1:], ", "))
			}
			override, _ := value.(map[string]any)
			temp, ok := override["targetTemperature"].(float64)
			if len(override) != 1 || !ok || math.IsInf(temp, 0) || math.IsNaN(temp) {
				return fmt.Errorf("override %q needs a numeric targetTemperature", key)
			}
		}
	}
	id, _ := plan["id"].(string)
	if draft && !heatingDraftID.MatchString(id) {
		return fmt.Errorf("provide a stable lowercase UUID as id")
	}
	if !heatingPlanID.MatchString(id) {
		return fmt.Errorf("invalid plan ID")
	}
	if name, _ := plan["name"].(string); strings.TrimSpace(name) == "" {
		return fmt.Errorf("provide a non-empty name")
	}
	enabled, ok := plan["enabled"].(bool)
	if !ok {
		return fmt.Errorf("enabled must be true or false")
	}
	if draft && enabled {
		return fmt.Errorf("draft requires explicit enabled: false")
	}
	targets := 0
	for _, key := range []string{"devices", "zones"} {
		raw := plan[key]
		if raw == nil {
			continue
		}
		list, ok := raw.([]any)
		if !ok {
			return fmt.Errorf("%s must be an array of IDs", key)
		}
		for _, item := range list {
			if id, _ := item.(string); !heatingDraftID.MatchString(id) {
				return fmt.Errorf("%s must contain lowercase UUIDs", key)
			}
		}
		targets += len(list)
	}
	if draft && targets == 0 {
		return fmt.Errorf("draft must target at least one zone or device")
	}
	schedule, ok := plan["schedule"].([]any)
	if !ok || draft && len(schedule) == 0 {
		return fmt.Errorf("provide a non-empty schedule")
	}
	seen := map[[3]float64]bool{}
	for i, item := range schedule {
		point, _ := item.(map[string]any)
		size := 4
		if index, ok := point["index"]; ok { // written by the app's own editor
			if n, ok := index.(float64); !ok || n < 0 || n != math.Trunc(n) {
				return fmt.Errorf("schedule[%d] has an invalid index", i)
			}
			size = 5
		}
		day, dayOK := point["day"].(float64)
		hour, hourOK := point["hour"].(float64)
		minute, minuteOK := point["minute"].(float64)
		temp, tempOK := point["targetTemperature"].(float64)
		if len(point) != size || !dayOK || !hourOK || !minuteOK || !tempOK || day < 0 || day > 6 ||
			hour < 0 || hour > 23 || minute < 0 || minute > 59 || day != math.Trunc(day) ||
			hour != math.Trunc(hour) || minute != math.Trunc(minute) || math.IsNaN(temp) || math.IsInf(temp, 0) {
			return fmt.Errorf("schedule[%d] needs valid day (0 = Sunday), hour, minute and targetTemperature", i)
		}
		key := [3]float64{day, hour, minute}
		if seen[key] {
			return fmt.Errorf("schedule[%d] duplicates an existing day and time", i)
		}
		seen[key] = true
	}
	return nil
}

// heatingInventory holds the zones and thermostats Heating Scheduler can
// target, by ID. The app silently drops any other target on write.
type heatingInventory struct{ zones, devices map[string]string }

func readHeatingInventory() (heatingInventory, error) {
	inv := heatingInventory{zones: map[string]string{}, devices: map[string]string{}}
	for _, src := range []struct {
		get  func() (json.RawMessage, error)
		into map[string]string
	}{{apiClient.GetHeatingZones, inv.zones}, {apiClient.GetHeatingDevices, inv.devices}} {
		raw, err := src.get()
		if err != nil {
			return inv, heatingAPIError("list zones and devices", err)
		}
		var items []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &items); err != nil {
			return inv, fmt.Errorf("expected a zone or device array from Heating Scheduler")
		}
		for _, item := range items {
			src.into[item.ID] = item.Name
		}
	}
	return inv, nil
}

// targetNames names a plan's zones and devices; targets the app no longer
// knows are counted, since it skips them.
func (inv heatingInventory) targetNames(plan map[string]any) []string {
	var names []string
	unknown := 0
	for _, kind := range []struct {
		key   string
		known map[string]string
	}{{"zones", inv.zones}, {"devices", inv.devices}} {
		for _, id := range stringList(plan[kind.key]) {
			if name, ok := kind.known[id]; ok {
				names = append(names, name)
			} else {
				unknown++
			}
		}
	}
	if unknown > 0 {
		names = append(names, fmt.Sprintf("(%d unknown)", unknown))
	}
	return names
}

// heatingThermostats expands a plan to the thermostats the app sets: its
// devices plus the thermostats placed directly in its zones.
func heatingThermostats(plan map[string]any, inv heatingInventory, deviceZone map[string]string) map[string]bool {
	out := map[string]bool{}
	for _, id := range stringList(plan["devices"]) {
		if _, ok := inv.devices[id]; ok {
			out[id] = true
		}
	}
	for _, zone := range stringList(plan["zones"]) {
		for id := range inv.devices {
			if deviceZone[id] == zone {
				out[id] = true
			}
		}
	}
	return out
}

func readDeviceZones() (map[string]string, error) {
	raw, err := apiClient.GetDevices()
	if err != nil {
		return nil, err
	}
	var devices map[string]struct {
		Zone string `json:"zone"`
	}
	if err := json.Unmarshal(raw, &devices); err != nil {
		return nil, fmt.Errorf("unexpected device list from Homey")
	}
	zones := map[string]string{}
	for id, d := range devices {
		zones[id] = d.Zone
	}
	return zones, nil
}

func verifyHeatingTargets(plan map[string]any, inv heatingInventory) error {
	for _, id := range stringList(plan["zones"]) {
		if _, ok := inv.zones[id]; !ok {
			return fmt.Errorf("zone %s is unknown to Heating Scheduler, which would silently drop it", id)
		}
	}
	for _, id := range stringList(plan["devices"]) {
		if _, ok := inv.devices[id]; !ok {
			return fmt.Errorf("device %s is not a thermostat Heating Scheduler can set; it would be silently dropped", id)
		}
		device, err := apiClient.GetDevice(id)
		if err != nil {
			return fmt.Errorf("verify target thermostat: %w", err)
		}
		if err := verifyHeatingDevice(device, id, plan); err != nil {
			return err
		}
	}
	return nil
}

func verifyHeatingDevice(raw json.RawMessage, id string, plan map[string]any) error {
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
	if !slices.Contains(device.Capabilities, "target_temperature") {
		return fmt.Errorf("target device has no target_temperature capability")
	}
	meta := device.CapabilitiesObj["target_temperature"]
	if meta.Setable != nil && !*meta.Setable {
		return fmt.Errorf("target thermostat does not support writing target_temperature")
	}
	check := func(v float64) error {
		if (meta.Min != nil && v < *meta.Min) || (meta.Max != nil && v > *meta.Max) {
			return fmt.Errorf("temperature %.2f is outside target thermostat's supported range", v)
		}
		return nil
	}
	for _, point := range plan["schedule"].([]any) {
		if err := check(point.(map[string]any)["targetTemperature"].(float64)); err != nil {
			return err
		}
	}
	overrides, _ := plan["overrides"].(map[string]any)
	for _, override := range overrides {
		if err := check(override.(map[string]any)["targetTemperature"].(float64)); err != nil {
			return err
		}
	}
	return nil
}

func schedulePoints(value any) [][4]float64 {
	list, _ := value.([]any)
	out := make([][4]float64, 0, len(list))
	for _, item := range list {
		p, _ := item.(map[string]any)
		day, _ := p["day"].(float64)
		hour, _ := p["hour"].(float64)
		minute, _ := p["minute"].(float64)
		temp, _ := p["targetTemperature"].(float64)
		out = append(out, [4]float64{day, hour, minute, temp})
	}
	return out
}

func sortedStrings(value any) []string {
	list := stringList(value)
	sort.Strings(list)
	return list
}

func heatingThermostatMode(plan map[string]any) float64 {
	mode, _ := plan["thermostatMode"].(float64) // null means automatic (0)
	return mode
}

// heatingPlanMatches reports whether a stored plan holds what was written.
// The app drops thermostatMode on disabled plans, and treats empty target
// lists, empty overrides and schedule indexes as equivalent to their absence.
func heatingPlanMatches(actual, expected map[string]any) bool {
	for _, key := range []string{"id", "name", "enabled"} {
		if !reflect.DeepEqual(actual[key], expected[key]) {
			return false
		}
	}
	if d, _ := expected["description"].(string); d != "" && actual["description"] != d {
		return false
	}
	for _, key := range []string{"devices", "zones"} {
		if !slices.Equal(sortedStrings(actual[key]), sortedStrings(expected[key])) {
			return false
		}
	}
	if !slices.Equal(schedulePoints(actual["schedule"]), schedulePoints(expected["schedule"])) {
		return false
	}
	actualOverrides, _ := actual["overrides"].(map[string]any)
	expectedOverrides, _ := expected["overrides"].(map[string]any)
	if !reflect.DeepEqual(actualOverrides, expectedOverrides) && (len(actualOverrides) > 0 || len(expectedOverrides) > 0) {
		return false
	}
	return expected["enabled"] != true || heatingThermostatMode(actual) == heatingThermostatMode(expected)
}

func findHeatingDraft(plans []map[string]any, draft map[string]any) (bool, error) {
	id := draft["id"].(string)
	name := strings.TrimSpace(draft["name"].(string))
	found := false
	for _, p := range plans {
		if p["id"] == id {
			if found || !heatingPlanMatches(p, draft) {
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

func backupAllHeatingPlans(plans []map[string]any, label string) (string, error) {
	data, err := json.Marshal(plans)
	if err != nil {
		return "", err
	}
	path, err := backupHeatingPlans("heating-plans-before-"+label, data)
	if err != nil {
		return "", fmt.Errorf("backup before %s: %w", label, err)
	}
	return path, nil
}

// writeHeatingPlan backs up every plan, writes one and verifies the result.
// The read-back decides: a timed-out write that was stored still succeeds.
func writeHeatingPlan(plans []map[string]any, plan map[string]any, label string) (map[string]any, string, error) {
	id := plan["id"].(string)
	backup, err := backupAllHeatingPlans(plans, label+"-"+id)
	if err != nil {
		return nil, "", err
	}
	writeErr := apiClient.PutHeatingPlan(id, plan)
	actual, readErr := readHeatingPlan(id)
	if readErr == nil && heatingPlanMatches(actual, plan) {
		return actual, backup, nil
	}
	if writeErr != nil {
		return nil, backup, heatingAPIError(label+" not verified; inspect plan "+id+" before retrying (backup: "+backup+")", writeErr)
	}
	return nil, backup, fmt.Errorf("%s of plan %s was not verified; inspect the plan and its targets before retrying (backup: %s)", label, id, backup)
}

var heatingDraftCmd = &cobra.Command{
	Use: "draft <plan.json>", Short: "Preview or create a new disabled plan",
	Long: `Validates a new plan and its zones and thermostats against this Homey. No
writes unless --apply is given. Use a stable UUID as id, "enabled": false and
the app's plan format (see heating get). An existing plan is never overwritten
or enabled by this command; use update and enable for that.

Example plan targeting a zone:
  {"id": "<uuid>", "name": "Bad", "enabled": false, "zones": ["<zone-id>"],
   "schedule": [{"day": 1, "hour": 6, "minute": 0, "targetTemperature": 24}],
   "overrides": {"Holiday": {"targetTemperature": 20}}}`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		draft, err := readFlowDocument(args[0])
		if err != nil {
			return err
		}
		if err := validateHeatingPlan(draft, true); err != nil {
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
		inv, err := readHeatingInventory()
		if err != nil {
			return err
		}
		if err := verifyHeatingTargets(draft, inv); err != nil {
			return err
		}
		apply, _ := cmd.Flags().GetBool("apply")
		if found || !apply {
			return printJSONValue(map[string]any{"dryRun": !apply, "alreadyExists": found, "plan": draft})
		}
		actual, backup, err := writeHeatingPlan(plans, draft, "draft")
		if err != nil {
			return err
		}
		return printJSONValue(map[string]any{"created": true, "verified": true, "backup": backup, "plan": actual})
	},
}

var heatingUpdateCmd = &cobra.Command{
	Use: "update <plan> <patch.json>", Short: "Change fields of an existing plan",
	Long: `Merges the top-level fields of patch.json (or - for stdin) into the plan: name,
description, devices, zones, schedule, overrides or thermostatMode. A field set
to null is removed; schedule and overrides are replaced as a whole. The result
is validated and its targets checked, all plans are backed up, and the plan is
read back. An enabled plan applies the change right away. Switch plans on and
off with enable and disable.

Examples:
  homeyctl heating update "Bad" patch.json --dry-run
  echo '{"zones": ["<zone-id>"], "devices": []}' | homeyctl heating update "Bad" -`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		patch, err := readFlowDocument(args[1])
		if err != nil {
			return err
		}
		if _, ok := patch["id"]; ok {
			return fmt.Errorf("a plan's id cannot change")
		}
		if _, ok := patch["enabled"]; ok {
			return fmt.Errorf("use heating enable or heating disable to switch a plan on or off")
		}
		plans, err := readHeatingPlans()
		if err != nil {
			return err
		}
		current, err := findHeatingPlan(plans, args[0])
		if err != nil {
			return err
		}
		next := maps.Clone(current)
		for key, value := range patch {
			if value == nil {
				delete(next, key)
			} else {
				next[key] = value
			}
		}
		if err := validateHeatingPlan(next, false); err != nil {
			return err
		}
		for _, p := range plans {
			if p["id"] != next["id"] && strings.EqualFold(strings.TrimSpace(fmt.Sprint(p["name"])), strings.TrimSpace(next["name"].(string))) {
				return fmt.Errorf("a different plan already has the name %q", next["name"])
			}
		}
		inv, err := readHeatingInventory()
		if err != nil {
			return err
		}
		if err := verifyHeatingTargets(next, inv); err != nil {
			return err
		}
		if dryRun, _ := cmd.Flags().GetBool("dry-run"); dryRun {
			return printJSONValue(map[string]any{"dryRun": true, "before": current, "after": next})
		}
		actual, backup, err := writeHeatingPlan(plans, next, "update")
		if err != nil {
			return err
		}
		return printJSONValue(map[string]any{"updated": true, "verified": true, "backup": backup, "plan": actual})
	},
}

var heatingEnableCmd = &cobra.Command{
	Use: "enable <plan>", Short: "Enable a plan (shows its effect without --yes)",
	Long: `Enabling a plan makes Heating Scheduler set its thermostats from now on. Without
--yes the command shows the thermostats and the temperature the plan would set right now and
the enabled plans that also set those thermostats, and changes nothing.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error { return setHeatingPlanEnabled(cmd, args[0], true) },
}

var heatingDisableCmd = &cobra.Command{
	Use: "disable <plan>", Short: "Disable a plan",
	Long: `Stops Heating Scheduler from setting the plan's thermostats; they keep their
last temperature. The app clears a disabled plan's thermostatMode.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error { return setHeatingPlanEnabled(cmd, args[0], false) },
}

func setHeatingPlanEnabled(cmd *cobra.Command, nameOrID string, enabled bool) error {
	plans, err := readHeatingPlans()
	if err != nil {
		return err
	}
	current, err := findHeatingPlan(plans, nameOrID)
	if err != nil {
		return err
	}
	if current["enabled"] == enabled {
		return printJSONValue(map[string]any{"changed": false, "plan": current})
	}
	next := maps.Clone(current)
	next["enabled"] = enabled
	label := "disable"
	if enabled {
		label = "enable"
		if err := validateHeatingPlan(next, false); err != nil {
			return err
		}
		inv, err := readHeatingInventory()
		if err != nil {
			return err
		}
		if err := verifyHeatingTargets(next, inv); err != nil {
			return err
		}
		if yes, _ := cmd.Flags().GetBool("yes"); !yes {
			mode, err := readHeatingMode()
			if err != nil {
				return err
			}
			return printHeatingEnableEffects(next, plans, inv, mode, time.Now())
		}
	}
	actual, backup, err := writeHeatingPlan(plans, next, label)
	if err != nil {
		return err
	}
	return printJSONValue(map[string]any{"changed": true, "verified": true, "backup": backup, "plan": actual})
}

// heatingTargetNow is what the app computes for a plan: a thermostat mode
// other than automatic keeps the thermostat's own setpoint, then the override
// for the global mode, then the last schedule point before now (weekly wrap).
func heatingTargetNow(plan map[string]any, mode int, now time.Time) (string, *float64) {
	if heatingThermostatMode(plan) != 0 {
		return "thermostatMode keeps the thermostat's own setpoint", nil
	}
	overrides, _ := plan["overrides"].(map[string]any)
	if mode > 0 && mode < len(heatingModes) {
		if o, ok := overrides[heatingModes[mode]].(map[string]any); ok {
			temp := o["targetTemperature"].(float64)
			return "override for " + heatingModes[mode], &temp
		}
	}
	points := schedulePoints(plan["schedule"])
	if len(points) == 0 {
		return "no schedule", nil
	}
	minuteOfWeek := func(p [4]float64) float64 { return p[0]*1440 + p[1]*60 + p[2] }
	nowMinute := float64(int(now.Weekday())*1440 + now.Hour()*60 + now.Minute())
	var best *[4]float64
	for i := range points {
		p := &points[i]
		if minuteOfWeek(*p) <= nowMinute && (best == nil || minuteOfWeek(*p) > minuteOfWeek(*best)) {
			best = p
		}
	}
	if best == nil { // before the week's first point: the last point still applies
		for i := range points {
			if best == nil || minuteOfWeek(points[i]) > minuteOfWeek(*best) {
				best = &points[i]
			}
		}
	}
	temp := best[3]
	return fmt.Sprintf("schedule point %s %02d:%02d", time.Weekday(int(best[0])), int(best[1]), int(best[2])), &temp
}

func printHeatingEnableEffects(plan map[string]any, plans []map[string]any, inv heatingInventory, mode int, now time.Time) error {
	reason, temp := heatingTargetNow(plan, mode, now)
	deviceZone, err := readDeviceZones()
	if err != nil {
		return fmt.Errorf("find the thermostats in the plan's zones: %w", err)
	}
	mine := heatingThermostats(plan, inv, deviceZone)
	thermostats, conflicts := []string{}, []string{}
	for id := range mine {
		thermostats = append(thermostats, inv.devices[id])
	}
	sort.Strings(thermostats)
	for _, p := range plans {
		if p["id"] == plan["id"] || p["enabled"] != true {
			continue
		}
		for id := range heatingThermostats(p, inv, deviceZone) {
			if mine[id] {
				conflicts = append(conflicts, fmt.Sprint(p["name"]))
				break
			}
		}
	}
	modeName := heatingModeName(mode)
	if isJSON() {
		return printJSONValue(map[string]any{
			"dryRun": true, "plan": plan["name"], "targets": inv.targetNames(plan),
			"mode": modeName, "targetNow": temp, "reason": reason, "conflictingPlans": conflicts,
		})
	}
	fmt.Printf("Enabling %q (%s) makes Heating Scheduler set: %s\n", plan["name"], strings.Join(inv.targetNames(plan), ", "), orNone(thermostats))
	if temp != nil {
		fmt.Printf("Right now (mode %s): %g °C, from the %s.\n", modeName, *temp, reason)
	} else {
		fmt.Printf("Right now (mode %s): %s.\n", modeName, reason)
	}
	if len(conflicts) > 0 {
		fmt.Printf("Enabled plans that also set these thermostats: %s. The conflict policy picks one temperature (by default the highest).\n", strings.Join(conflicts, ", "))
	}
	fmt.Println("Nothing changed. Add --yes to enable the plan.")
	return nil
}

var heatingDeleteCmd = &cobra.Command{
	Use: "delete <plan>", Short: "Delete a plan (requires --force)",
	Long: `Backs up every plan and deletes one. Refuses while a flow or HomeyScript refers
to the plan, since its card would break.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if force, _ := cmd.Flags().GetBool("force"); !force {
			return fmt.Errorf("deleting a plan requires --force; all plans are backed up first")
		}
		plans, err := readHeatingPlans()
		if err != nil {
			return err
		}
		plan, err := findHeatingPlan(plans, args[0])
		if err != nil {
			return err
		}
		id, name := plan["id"].(string), fmt.Sprint(plan["name"])
		index, err := loadUsageIndexFunc()
		if err != nil {
			return fmt.Errorf("check which flows use the plan: %w", err)
		}
		usage := index.find(id, name, "")
		var users []string
		for _, f := range usage.Flows {
			users = append(users, "flow "+f.Name)
		}
		for _, s := range usage.Scripts {
			users = append(users, "script "+s.Name)
		}
		if len(users) > 0 {
			return fmt.Errorf("plan %q is used by %s; change those first", name, strings.Join(users, ", "))
		}
		backup, err := backupAllHeatingPlans(plans, "delete-"+id)
		if err != nil {
			return err
		}
		deleteErr := apiClient.DeleteHeatingPlan(id)
		after, readErr := readHeatingPlans()
		if readErr == nil && !slices.ContainsFunc(after, func(p map[string]any) bool { return p["id"] == id }) {
			return printJSONValue(map[string]any{"deleted": true, "verified": true, "backup": backup, "plan": name})
		}
		if deleteErr != nil {
			return heatingAPIError("delete plan "+id+" (backup: "+backup+")", deleteErr)
		}
		return fmt.Errorf("plan %s still exists after delete (backup: %s)", id, backup)
	},
}

var heatingResetCmd = &cobra.Command{
	Use: "reset", Short: "Replace every plan with the app's default plans (requires --force)",
	Long: `Replaces all plans with Heating Scheduler's built-in default plans. Every plan
is backed up first; undo with heating restore <backup>.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		if force, _ := cmd.Flags().GetBool("force"); !force {
			return fmt.Errorf("reset replaces every plan and requires --force; all plans are backed up first")
		}
		plans, err := readHeatingPlans()
		if err != nil {
			return err
		}
		backup, err := backupAllHeatingPlans(plans, "reset")
		if err != nil {
			return err
		}
		if _, err := apiClient.ResetHeatingPlans(); err != nil {
			return heatingAPIError("reset plans (backup: "+backup+")", err)
		}
		after, err := readHeatingPlans()
		if err != nil {
			return err
		}
		return printJSONValue(map[string]any{
			"reset": true, "before": len(plans), "after": len(after), "backup": backup,
			"undo": "homeyctl heating restore " + backup,
		})
	},
}

var heatingRestoreCmd = &cobra.Command{
	Use: "restore <backup.json>", Short: "Make the plans match a backup",
	Long: `Reads a plan list saved by a heating write (or heating list --json) and makes
Heating Scheduler match it: plans that differ or are missing are written, and
plans that are not in the backup are deleted. The current plans are backed up
first, and every plan is read back. Use --dry-run to see the changes.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := os.ReadFile(args[0])
		if err != nil {
			return err
		}
		var wanted []map[string]any
		if err := json.Unmarshal(data, &wanted); err != nil || wanted == nil {
			return fmt.Errorf("backup must be a JSON array of plans")
		}
		wantedIDs := map[string]bool{}
		for i, p := range wanted {
			if err := validateHeatingPlan(p, false); err != nil {
				return fmt.Errorf("backup plan %d: %w", i, err)
			}
			if wantedIDs[p["id"].(string)] {
				return fmt.Errorf("backup has plan %v twice", p["id"])
			}
			wantedIDs[p["id"].(string)] = true
		}
		plans, err := readHeatingPlans()
		if err != nil {
			return err
		}
		current := map[string]map[string]any{}
		for _, p := range plans {
			current[p["id"].(string)] = p
		}
		inv, err := readHeatingInventory()
		if err != nil {
			return err
		}
		write, remove, unknown := []string{}, []string{}, []string{}
		for _, p := range wanted {
			if c, ok := current[p["id"].(string)]; !ok || !heatingPlanMatches(c, p) {
				write = append(write, fmt.Sprint(p["name"]))
				if verifyHeatingTargets(p, inv) != nil {
					unknown = append(unknown, fmt.Sprint(p["name"]))
				}
			}
		}
		for _, p := range plans {
			if !wantedIDs[p["id"].(string)] {
				remove = append(remove, fmt.Sprint(p["name"]))
			}
		}
		summary := map[string]any{"write": write, "delete": remove, "targetsMissingOrInvalid": unknown}
		if dryRun, _ := cmd.Flags().GetBool("dry-run"); dryRun || len(write)+len(remove) == 0 {
			summary["dryRun"] = dryRun
			return printJSONValue(summary)
		}
		backup, err := backupAllHeatingPlans(plans, "restore")
		if err != nil {
			return err
		}
		summary["backup"] = backup
		for _, p := range wanted {
			if c, ok := current[p["id"].(string)]; !ok || !heatingPlanMatches(c, p) {
				_ = apiClient.PutHeatingPlan(p["id"].(string), p) // judged by the read-back below
			}
		}
		for _, p := range plans {
			if !wantedIDs[p["id"].(string)] {
				_ = apiClient.DeleteHeatingPlan(p["id"].(string))
			}
		}
		after, err := readHeatingPlans()
		if err != nil {
			return fmt.Errorf("restore not verified (backup: %s): %w", backup, err)
		}
		problems := []string{}
		stored := map[string]map[string]any{}
		for _, p := range after {
			stored[p["id"].(string)] = p
			if !wantedIDs[p["id"].(string)] {
				problems = append(problems, fmt.Sprintf("%v still exists", p["name"]))
			}
		}
		for _, p := range wanted {
			if s, ok := stored[p["id"].(string)]; !ok || !heatingPlanMatches(s, p) {
				problems = append(problems, fmt.Sprintf("%v differs from the backup", p["name"]))
			}
		}
		summary["verified"] = len(problems) == 0
		summary["problems"] = problems
		if err := printJSONValue(summary); err != nil {
			return err
		}
		if len(problems) > 0 {
			return fmt.Errorf("restore incomplete; inspect the plans (backup of the state before: %s)", backup)
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(heatingCmd)
	heatingCmd.AddCommand(heatingListCmd, heatingGetCmd, heatingDraftCmd, heatingUpdateCmd, heatingEnableCmd,
		heatingDisableCmd, heatingDeleteCmd, heatingResetCmd, heatingRestoreCmd)
	heatingDraftCmd.Flags().Bool("apply", false, "Create the disabled plan after validation and backup")
	heatingUpdateCmd.Flags().Bool("dry-run", false, "Show the plan before and after without writing")
	heatingEnableCmd.Flags().Bool("yes", false, "Enable the plan; without it, only show what enabling does")
	heatingDeleteCmd.Flags().Bool("force", false, "Confirm deletion (all plans are backed up first)")
	heatingResetCmd.Flags().Bool("force", false, "Confirm replacing every plan (all plans are backed up first)")
	heatingRestoreCmd.Flags().Bool("dry-run", false, "Show which plans would be written or deleted")
}
