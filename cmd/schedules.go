package cmd

import (
	"encoding/json"
	"fmt"
	"maps"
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

// The device groups Homey accepts; other classes, such as virtual switches, cannot be targets.
var scheduleClassGroups = []string{"light", "socket", "climate", "fan", "windowcoverings"}

var scheduleDays = []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"}

var scheduleTime = regexp.MustCompile(`^(?:[01]\d|2[0-3]):[0-5]\d$`)

var schedulesCmd = &cobra.Command{
	Use: "schedules", Aliases: []string{"schedule"}, Short: "Inspect and manage Homey Schedules",
	Long: `Homey Schedules (firmware 13.6.0 and later) keep devices in a chosen state
during events that repeat on chosen weekdays. An event starts and ends at a
time or at sunrise/sunset with an offset in minutes, can wait for conditions
(zone activity, presence, Logic variables, device capabilities) and sets each
target's capabilities, optionally with a transition. When an event ends a
target goes to its default state, but only if it has one: the Homey app sets
one when you build a schedule there, while a target added through the API has
none and is left as it is (set it with default-state). A manual change lasts
until an event starts or ends or a condition changes. Enabling or changing a
schedule during an event applies that event's state at once; outside events
nothing is written until the next event starts.

Flows can enable and disable a schedule and check whether it is enabled.

Schedules:  list, get, create, update, enable, disable, delete, restore
Targets:    targets, default-state
Runtime:    state, log

Homey checks only the JSON shape. This command also checks that targets,
capabilities, zones, users, Logic variables and the folder exist. Every write
backs up the affected schedule first and reads the result back.`,
}

func schedulesAPIError(operation string, err error) error {
	return fmt.Errorf("could not %s: %w (Schedules need Homey firmware 13.6.0 or later and the homey.schedule scope)", operation, err)
}

func readSchedules() ([]map[string]any, error) {
	raw, err := apiClient.GetSchedules()
	if err != nil {
		return nil, schedulesAPIError("list schedules", err)
	}
	var byID map[string]map[string]any
	if err := json.Unmarshal(raw, &byID); err != nil || byID == nil {
		return nil, fmt.Errorf("expected a schedule map from Homey")
	}
	list := make([]map[string]any, 0, len(byID))
	for id, s := range byID {
		if s["id"] == nil {
			s["id"] = id
		}
		list = append(list, s)
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := scheduleName(list[i]), scheduleName(list[j])
		if a != b {
			return a < b
		}
		return fmt.Sprint(list[i]["id"]) < fmt.Sprint(list[j]["id"])
	})
	return list, nil
}

func readSchedule(id string) (map[string]any, error) {
	raw, err := apiClient.GetSchedule(id)
	if err != nil {
		return nil, schedulesAPIError("get schedule", err)
	}
	var s map[string]any
	if err := json.Unmarshal(raw, &s); err != nil || s["id"] != id {
		return nil, fmt.Errorf("requested schedule ID was not returned by Homey")
	}
	return s, nil
}

func scheduleName(s map[string]any) string {
	name, _ := s["name"].(string)
	return name
}

// findSchedule matches an exact ID first, then a unique name ignoring case.
func findSchedule(list []map[string]any, nameOrID string) (map[string]any, error) {
	for _, s := range list {
		if s["id"] == nameOrID {
			return s, nil
		}
	}
	var match map[string]any
	for _, s := range list {
		if strings.EqualFold(strings.TrimSpace(scheduleName(s)), strings.TrimSpace(nameOrID)) {
			if match != nil {
				return nil, fmt.Errorf("several schedules are named %q; use the schedule ID", nameOrID)
			}
			match = s
		}
	}
	if match == nil {
		return nil, fmt.Errorf("no schedule has the ID or name %q", nameOrID)
	}
	return match, nil
}

// scheduleInventory holds what a schedule may refer to.
type scheduleInventory struct {
	devices   map[string]Device
	zones     map[string]Zone
	users     map[string]string
	variables map[string]Variable
	folders   map[string]string
	moods     map[string]string
}

func readScheduleInventory() (*scheduleInventory, error) {
	inv := &scheduleInventory{devices: map[string]Device{}, users: map[string]string{}, folders: map[string]string{}, moods: map[string]string{}}
	raw, err := apiClient.GetDevices()
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &inv.devices); err != nil {
		return nil, fmt.Errorf("failed to parse devices: %w", err)
	}
	if inv.zones, err = loadZones(); err != nil {
		return nil, err
	}
	if inv.variables, err = loadVariables(); err != nil {
		return nil, err
	}
	named := func(get func() (json.RawMessage, error), into map[string]string, what string) error {
		raw, err := get()
		if err != nil {
			return err
		}
		var items map[string]struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &items); err != nil {
			return fmt.Errorf("failed to parse %s: %w", what, err)
		}
		for id, item := range items {
			into[id] = item.Name
		}
		return nil
	}
	if err := named(apiClient.GetUsers, inv.users, "users"); err != nil {
		return nil, err
	}
	if err := named(apiClient.GetFlowFolders, inv.folders, "flow folders"); err != nil {
		return nil, err
	}
	if err := named(apiClient.GetMoods, inv.moods, "moods"); err != nil {
		return nil, err
	}
	return inv, nil
}

func (inv *scheduleInventory) targetName(uri string) string {
	kind, id, _ := strings.Cut(strings.TrimPrefix(uri, "homey:"), ":")
	switch kind {
	case "device":
		if d, ok := inv.devices[id]; ok {
			return d.Name
		}
	case "mood":
		if name, ok := inv.moods[id]; ok {
			return name
		}
	case "variable":
		if v, ok := inv.variables[id]; ok {
			return v.Name
		}
	}
	return uri + " (missing)"
}

// validateSchedule checks a complete schedule document against Homey's
// schema and this Homey's objects. Homey itself accepts dangling references.
func validateSchedule(s map[string]any, inv *scheduleInventory) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if name, ok := s["name"].(string); !ok || strings.TrimSpace(name) == "" {
		add("name must be a nonempty string")
	}
	if folder, ok := s["folder"].(string); ok {
		if _, found := inv.folders[folder]; !found {
			add("folder %s does not exist (use a flow folder ID or null for the root)", folder)
		}
	}
	target, _ := s["target"].(map[string]any)
	if target == nil {
		add("target is required, for example {\"type\": \"device\", \"classGroup\": \"light\"}")
	} else if group, ok := target["classGroup"].(string); ok && !slices.Contains(scheduleClassGroups, group) {
		add("target classGroup %q is not supported by Homey (use %s)", group, strings.Join(scheduleClassGroups, ", "))
	}
	targets := map[string]bool{}
	for _, uri := range stringList(s["targetUris"]) {
		targets[uri] = true
		kind, id, _ := strings.Cut(strings.TrimPrefix(uri, "homey:"), ":")
		switch kind {
		case "device":
			if _, ok := inv.devices[id]; !ok {
				add("target %s is not a device on this Homey", uri)
			}
		case "mood":
			if _, ok := inv.moods[id]; !ok {
				add("target %s is not a mood on this Homey", uri)
			}
		case "variable":
			if _, ok := inv.variables[id]; !ok {
				add("target %s is not a Logic variable on this Homey", uri)
			}
		}
	}
	if len(targets) == 0 {
		add("targetUris must list at least one target, such as homey:device:<id>")
	}
	events, ok := s["events"].([]any)
	if !ok {
		add("events must be an array")
	}
	for i, e := range events {
		event, ok := e.(map[string]any)
		if !ok {
			add("event %d must be an object", i+1)
			continue
		}
		for _, edge := range []string{"start", "end"} {
			validateScheduleEdge(event[edge], fmt.Sprintf("event %d %s", i+1, edge), add)
		}
		days := stringList(event["days"])
		if len(days) == 0 {
			add("event %d needs at least one day", i+1)
		}
		for _, d := range days {
			if !slices.Contains(scheduleDays, d) {
				add("event %d: unknown day %q (use monday … sunday)", i+1, d)
			}
		}
		for _, key := range []string{"state", "endState"} {
			state, _ := event[key].(map[string]any)
			if key == "state" && state == nil {
				add("event %d needs a state", i+1)
			}
			for uri, value := range state {
				where := fmt.Sprintf("event %d %s", i+1, key)
				if !targets[uri] {
					add("%s sets %s, which is not in targetUris", where, uri)
					continue
				}
				validateScheduleState(uri, value, where, inv, add)
			}
		}
		if state, ok := event["state"].(map[string]any); ok {
			for _, uri := range stringList(s["targetUris"]) {
				if _, ok := state[uri]; !ok {
					add("event %d state needs every target; add %s (use {\"capabilities\":{}} to leave it as is during the event)", i+1, uri)
				}
			}
		}
		if conditions, ok := event["conditions"].(map[string]any); ok {
			validateScheduleConditions(conditions, fmt.Sprintf("event %d", i+1), inv, add)
		}
	}
	return problems
}

func validateScheduleEdge(value any, where string, add func(string, ...any)) {
	if value == nil {
		return // an open start or end
	}
	edge, ok := value.(map[string]any)
	if !ok {
		add("%s must be an object or null", where)
		return
	}
	switch edge["type"] {
	case "time":
		if t, _ := edge["time"].(string); !scheduleTime.MatchString(t) {
			add("%s time must be HH:MM (24 h)", where)
		}
	case "sunrise", "sunset":
		if offset, ok := edge["offset"]; ok {
			if _, isNumber := offset.(float64); !isNumber {
				add("%s offset must be a number of minutes", where)
			}
		}
	default:
		add("%s type must be time, sunrise or sunset", where)
	}
}

func validateScheduleState(uri string, value any, where string, inv *scheduleInventory, add func(string, ...any)) {
	state, ok := value.(map[string]any)
	if !ok {
		add("%s for %s must be an object", where, uri)
		return
	}
	kind, id, _ := strings.Cut(strings.TrimPrefix(uri, "homey:"), ":")
	if kind == "variable" {
		if v, ok := inv.variables[id]; ok {
			validateVariableValue(v, state, where, add)
		}
		return
	}
	if kind != "device" {
		return
	}
	device, found := inv.devices[id]
	if !found {
		return // reported with the targets
	}
	capabilities, _ := state["capabilities"].(map[string]any)
	if _, has := state["capabilities"]; has && capabilities == nil {
		add("%s for %s: capabilities must be an object", where, device.Name)
	}
	for capID, v := range capabilities {
		capability, ok := device.CapabilitiesObj[capID]
		if !ok {
			add("%s: %s has no capability %s", where, device.Name, capID)
			continue
		}
		if capability.Setable != nil && !*capability.Setable {
			add("%s: %s.%s cannot be set", where, device.Name, capID)
		}
		switch capability.Type {
		case "boolean":
			if _, ok := v.(bool); !ok {
				add("%s: %s.%s needs true or false", where, device.Name, capID)
			}
		case "number":
			n, ok := v.(float64)
			if !ok {
				add("%s: %s.%s needs a number", where, device.Name, capID)
			} else if (capability.Min != nil && n < *capability.Min) || (capability.Max != nil && n > *capability.Max) {
				add("%s: %s.%s = %v is outside %v–%v", where, device.Name, capID, n, deref(capability.Min), deref(capability.Max))
			}
		case "enum":
			ids := make([]string, 0, len(capability.Values))
			for _, value := range capability.Values {
				ids = append(ids, value.ID)
			}
			if s, _ := v.(string); !slices.Contains(ids, s) {
				add("%s: %s.%s must be one of %s", where, device.Name, capID, strings.Join(ids, ", "))
			}
		}
	}
	options, _ := state["capabilitiesOptions"].(map[string]any)
	for capID := range options {
		if _, ok := capabilities[capID]; !ok {
			add("%s: capabilitiesOptions for %s.%s has no matching capability value", where, device.Name, capID)
		}
	}
}

// validateVariableValue checks a variable target's {"value": …} against the
// variable's type.
func validateVariableValue(v Variable, state map[string]any, where string, add func(string, ...any)) {
	value, ok := state["value"]
	if !ok {
		return // an empty state leaves the variable alone during the event
	}
	var fits bool
	switch v.Type {
	case "boolean":
		_, fits = value.(bool)
	case "number":
		_, fits = value.(float64)
	case "string":
		_, fits = value.(string)
	default:
		fits = true
	}
	if !fits {
		add("%s: Logic variable %s needs a %s value", where, v.Name, v.Type)
	}
}

func deref(f *float64) any {
	if f == nil {
		return "∞"
	}
	return *f
}

func validateScheduleConditions(conditions map[string]any, where string, inv *scheduleInventory, add func(string, ...any)) {
	for _, c := range anyList(conditions["zoneActivity"]) {
		if id, _ := c["zoneId"].(string); !hasKey(inv.zones, id) {
			add("%s: zone %q does not exist", where, id)
		}
	}
	for _, c := range anyList(conditions["presence"]) {
		users, _ := c["users"].(map[string]any)
		for _, id := range stringList(users["userIds"]) {
			if _, ok := inv.users[id]; !ok {
				add("%s: user %q does not exist", where, id)
			}
		}
	}
	for _, c := range anyList(conditions["logic"]) {
		vars, _ := c["variables"].(map[string]any)
		for _, id := range stringList(vars["variableIds"]) {
			if _, ok := inv.variables[id]; !ok {
				add("%s: Logic variable %q does not exist", where, id)
			}
		}
	}
	for _, c := range anyList(conditions["capabilities"]) {
		uri, _ := c["uri"].(string)
		rest, ok := strings.CutPrefix(uri, "homey:device:")
		if !ok {
			continue
		}
		id, capID, _ := strings.Cut(rest, ":")
		device, found := inv.devices[id]
		if !found {
			add("%s: capability condition device %s does not exist", where, id)
		} else if _, has := device.CapabilitiesObj[capID]; capID != "" && !has {
			add("%s: %s has no capability %s", where, device.Name, capID)
		}
	}
}

func hasKey[V any](m map[string]V, key string) bool {
	_, ok := m[key]
	return ok
}

func anyList(value any) []map[string]any {
	items, _ := value.([]any)
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func requireValidSchedule(s map[string]any, inv *scheduleInventory) error {
	if problems := validateSchedule(s, inv); len(problems) > 0 {
		return fmt.Errorf("schedule is invalid:\n  - %s", strings.Join(problems, "\n  - "))
	}
	return nil
}

// subsetMatches reports whether every field of want is present and equal in
// got. Homey adds event IDs, endState: null and defaults, so a stored
// schedule holds more than was written.
func subsetMatches(want, got any) bool {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return false
		}
		for key, value := range w {
			if !subsetMatches(value, g[key]) {
				return false
			}
		}
		return true
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			return false
		}
		for i := range w {
			if !subsetMatches(w[i], g[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(want, got)
	}
}

// scheduleMatches compares a written schedule with the stored one. Homey
// stores targetUris sorted, so their order does not count.
func scheduleMatches(want, got map[string]any) bool {
	sorted := func(m map[string]any) map[string]any {
		c := maps.Clone(m)
		if uris, ok := c["targetUris"].([]any); ok {
			uris = slices.Clone(uris)
			slices.SortFunc(uris, func(a, b any) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
			c["targetUris"] = uris
		}
		return c
	}
	return got != nil && subsetMatches(sorted(want), sorted(got))
}

func scheduleBody(s map[string]any) map[string]any {
	body := maps.Clone(s)
	delete(body, "id")
	return body
}

// writableSchedule is a JSON round trip, so typed values compare like read ones.
func writableSchedule(s map[string]any) map[string]any {
	data, _ := json.Marshal(s)
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return out
}

var backupSchedule = saveBackup

func backupOneSchedule(s map[string]any, label string) (string, error) {
	data, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	path, err := backupSchedule("schedule-before-"+label+"-"+fmt.Sprint(s["id"]), data)
	if err != nil {
		return "", fmt.Errorf("backup before %s: %w", label, err)
	}
	return path, nil
}

// writeSchedule backs up the current schedule, replaces it and verifies the
// stored result. The read-back decides: a timed-out write that was stored
// still succeeds.
func writeSchedule(current, next map[string]any, label string) (map[string]any, string, error) {
	id := current["id"].(string)
	backup, err := backupOneSchedule(current, label)
	if err != nil {
		return nil, "", err
	}
	body := writableSchedule(scheduleBody(next))
	_, writeErr := apiClient.UpdateSchedule(id, body)
	actual, readErr := readSchedule(id)
	if readErr == nil && scheduleMatches(body, actual) {
		return actual, backup, nil
	}
	if writeErr != nil {
		return nil, backup, schedulesAPIError(label+" schedule "+id+" (not verified; inspect it before retrying, backup: "+backup+")", writeErr)
	}
	return nil, backup, fmt.Errorf("%s of schedule %s was not verified; inspect it before retrying (backup: %s)", label, id, backup)
}

var dayShort = map[string]string{"monday": "Mon", "tuesday": "Tue", "wednesday": "Wed", "thursday": "Thu", "friday": "Fri", "saturday": "Sat", "sunday": "Sun"}

func daysSummary(days []string) string {
	set := map[string]bool{}
	for _, d := range days {
		set[d] = true
	}
	var idx []int
	for i, d := range scheduleDays {
		if set[d] {
			idx = append(idx, i)
		}
	}
	switch {
	case len(idx) == 7:
		return "daily"
	case len(idx) == 0:
		return "never"
	case len(idx) > 2 && idx[len(idx)-1]-idx[0] == len(idx)-1:
		return dayShort[scheduleDays[idx[0]]] + "–" + dayShort[scheduleDays[idx[len(idx)-1]]]
	}
	names := make([]string, len(idx))
	for i, n := range idx {
		names[i] = dayShort[scheduleDays[n]]
	}
	return strings.Join(names, ",")
}

func edgeSummary(value any) string {
	edge, ok := value.(map[string]any)
	if !ok {
		return "…"
	}
	var s string
	switch edge["type"] {
	case "time":
		s = fmt.Sprint(edge["time"])
	case "sunrise", "sunset":
		s = fmt.Sprint(edge["type"])
		if offset, _ := edge["offset"].(float64); offset != 0 {
			s += fmt.Sprintf("%+gm", offset)
		}
	default:
		s = "?"
	}
	if random, ok := edge["random"].(map[string]any); ok {
		s += fmt.Sprintf(" (±%v..%v)", random["min"], random["max"])
	}
	return s
}

func eventSummary(event map[string]any) string {
	s := fmt.Sprintf("%s %s→%s", daysSummary(stringList(event["days"])), edgeSummary(event["start"]), edgeSummary(event["end"]))
	if conditions, ok := event["conditions"].(map[string]any); ok {
		var kinds []string
		for _, k := range []string{"zoneActivity", "presence", "logic", "capabilities"} {
			if len(anyList(conditions[k])) > 0 {
				kinds = append(kinds, k)
			}
		}
		if len(kinds) > 0 {
			s += " if " + strings.Join(kinds, "+")
		}
	}
	return s
}

var schedulesListCmd = &cobra.Command{
	Use: "list", Short: "List schedules with their targets and events", Args: cobra.NoArgs,
	RunE: func(_ *cobra.Command, _ []string) error {
		list, err := readSchedules()
		if err != nil {
			return err
		}
		if isJSON() {
			return printJSONValue(list)
		}
		inv, _ := readScheduleInventory() // names are a convenience; IDs show without them
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tENABLED\tTARGETS\tEVENTS\tFOLDER\tID")
		for _, s := range list {
			targets := stringList(s["targetUris"])
			if inv != nil {
				for i, uri := range targets {
					targets[i] = inv.targetName(uri)
				}
			}
			var events []string
			for _, e := range anyList(s["events"]) {
				events = append(events, eventSummary(e))
			}
			folder := "-"
			if id, ok := s["folder"].(string); ok {
				folder = id
				if inv != nil && inv.folders[id] != "" {
					folder = inv.folders[id]
				}
			}
			fmt.Fprintf(w, "%s\t%v\t%s\t%s\t%s\t%v\n", scheduleName(s), s["enabled"] == true,
				strings.Join(targets, ", "), strings.Join(events, "; "), folder, s["id"])
		}
		return w.Flush()
	},
}

var schedulesGetCmd = &cobra.Command{
	Use: "get <schedule>", Short: "Read one full schedule (by ID or exact name)", Args: cobra.ExactArgs(1),
	RunE: func(_ *cobra.Command, args []string) error {
		list, err := readSchedules()
		if err != nil {
			return err
		}
		s, err := findSchedule(list, args[0])
		if err != nil {
			return err
		}
		full, err := readSchedule(s["id"].(string))
		if err != nil {
			return err
		}
		return printJSONValue(full)
	},
}

var schedulesCreateCmd = &cobra.Command{
	Use: "create <schedule.json>", Short: "Validate, then create a disabled schedule with --apply",
	Long: `Validates a new schedule against Homey's schema and this Homey's devices,
capabilities, zones, users, Logic variables and folders. Nothing is written
without --apply. The schedule is always created disabled; review it and use
enable. Homey picks the ID, so an "id" in the file is ignored.

Example: a light at 40 % from sunset to 23:00 on weekdays while someone is home:
  {"name": "Stue kveld", "folder": null,
   "target": {"type": "device", "classGroup": "light"},
   "targetUris": ["homey:device:<id>"],
   "events": [{"start": {"type": "sunset", "offset": 0},
               "end": {"type": "time", "time": "23:00"},
               "days": ["monday", "tuesday", "wednesday", "thursday", "friday"],
               "conditions": {"presence": [{"property": "present", "value": true,
                              "users": {"type": "all"}, "match": "any"}]},
               "state": {"homey:device:<id>": {"capabilities": {"dim": 0.4},
                         "capabilitiesOptions": {"dim": {"duration": {"number": 300}}}}}}]}`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		draft, err := readFlowDocument(args[0])
		if err != nil {
			return err
		}
		delete(draft, "id")
		draft["enabled"] = false
		if _, ok := draft["folder"]; !ok {
			draft["folder"] = nil
		}
		inv, err := readScheduleInventory()
		if err != nil {
			return err
		}
		if err := requireValidSchedule(draft, inv); err != nil {
			return err
		}
		list, err := readSchedules()
		if err != nil {
			return err
		}
		for _, s := range list {
			if strings.EqualFold(strings.TrimSpace(scheduleName(s)), strings.TrimSpace(scheduleName(draft))) {
				return fmt.Errorf("a schedule named %q already exists (%v); use update", scheduleName(draft), s["id"])
			}
		}
		if apply, _ := cmd.Flags().GetBool("apply"); !apply {
			return printJSONValue(map[string]any{"dryRun": true, "valid": true, "schedule": draft})
		}
		body := writableSchedule(draft)
		raw, createErr := apiClient.CreateSchedule(body)
		var created map[string]any
		if createErr == nil {
			_ = json.Unmarshal(raw, &created)
		}
		id, _ := created["id"].(string)
		if id == "" {
			// A timed-out create may still have been stored; never create twice blindly.
			return fmt.Errorf("create not confirmed (%v); run schedules list before retrying", createErr)
		}
		actual, err := readSchedule(id)
		if err != nil || !scheduleMatches(body, actual) {
			return fmt.Errorf("schedule %s was created but does not read back as written; inspect it", id)
		}
		return printJSONValue(map[string]any{"created": true, "verified": true, "enabled": false, "schedule": actual,
			"next": "Targets created through the API have no default state and are left as they are when an event ends; set one with schedules default-state before enabling."})
	},
}

var schedulesUpdateCmd = &cobra.Command{
	Use: "update <schedule> <patch.json>", Short: "Change fields of an existing schedule",
	Long: `Merges the top-level fields of patch.json (or - for stdin) into the schedule:
name, folder, target, targetUris or events. events is replaced as a whole;
keep each event's id to keep it. The result is validated, the schedule is
backed up and read back. An enabled schedule applies the change right away.
Switch schedules on and off with enable and disable.`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		patch, err := readFlowDocument(args[1])
		if err != nil {
			return err
		}
		if _, ok := patch["id"]; ok {
			return fmt.Errorf("a schedule's id cannot change")
		}
		if _, ok := patch["enabled"]; ok {
			return fmt.Errorf("use schedules enable or schedules disable to switch a schedule on or off")
		}
		list, err := readSchedules()
		if err != nil {
			return err
		}
		found, err := findSchedule(list, args[0])
		if err != nil {
			return err
		}
		current, err := readSchedule(found["id"].(string))
		if err != nil {
			return err
		}
		next := maps.Clone(current)
		maps.Copy(next, patch)
		inv, err := readScheduleInventory()
		if err != nil {
			return err
		}
		if err := requireValidSchedule(next, inv); err != nil {
			return err
		}
		for _, s := range list {
			if s["id"] != current["id"] && strings.EqualFold(strings.TrimSpace(scheduleName(s)), strings.TrimSpace(scheduleName(next))) {
				return fmt.Errorf("a different schedule already has the name %q", scheduleName(next))
			}
		}
		if dryRun, _ := cmd.Flags().GetBool("dry-run"); dryRun {
			return printJSONValue(map[string]any{"dryRun": true, "enabled": current["enabled"], "before": current, "after": next})
		}
		actual, backup, err := writeSchedule(current, next, "update")
		if err != nil {
			return err
		}
		return printJSONValue(map[string]any{"updated": true, "verified": true, "backup": backup, "schedule": actual})
	},
}

var schedulesEnableCmd = &cobra.Command{
	Use: "enable <schedule>", Short: "Enable a schedule (shows its effect without --yes)",
	Long: `Enabling a schedule makes Homey set its targets from now on (at once if an event
is running) and return them to their default state, if they have one, when an
event ends. Without --yes the command shows the targets, those without a
default state, the events, and the other schedules, flows and HomeyScripts that also
refer to those targets or to their zones (flows often switch a whole zone), and
changes nothing.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error { return setScheduleEnabled(cmd, args[0], true) },
}

var schedulesDisableCmd = &cobra.Command{
	Use: "disable <schedule>", Short: "Disable a schedule",
	Long: `Stops Homey from applying the schedule; its targets keep their current state.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error { return setScheduleEnabled(cmd, args[0], false) },
}

func setScheduleEnabled(cmd *cobra.Command, nameOrID string, enabled bool) error {
	list, err := readSchedules()
	if err != nil {
		return err
	}
	found, err := findSchedule(list, nameOrID)
	if err != nil {
		return err
	}
	current, err := readSchedule(found["id"].(string))
	if err != nil {
		return err
	}
	if current["enabled"] == enabled {
		return printJSONValue(map[string]any{"changed": false, "schedule": current})
	}
	next := maps.Clone(current)
	next["enabled"] = enabled
	label := "disable"
	if enabled {
		label = "enable"
		inv, err := readScheduleInventory()
		if err != nil {
			return err
		}
		if err := requireValidSchedule(next, inv); err != nil {
			return err
		}
		if yes, _ := cmd.Flags().GetBool("yes"); !yes {
			return printScheduleEnableEffects(next, list, inv)
		}
	}
	actual, backup, err := writeSchedule(current, next, label)
	if err != nil {
		return err
	}
	return printJSONValue(map[string]any{"changed": true, "verified": true, "backup": backup, "schedule": actual})
}

func enabledWord(enabled bool) string {
	if enabled {
		return "enabled"
	}
	return "disabled"
}

func printScheduleEnableEffects(s map[string]any, list []map[string]any, inv *scheduleInventory) error {
	targets := stringList(s["targetUris"])
	type control struct {
		Target    string   `json:"target"`
		Schedules []string `json:"otherEnabledSchedules"`
		Flows     []string `json:"flows"`
		Scripts   []string `json:"scripts"`
	}
	index, indexErr := loadUsageIndexFunc()
	var controls []control
	for _, uri := range targets {
		c := control{Target: inv.targetName(uri), Schedules: []string{}, Flows: []string{}, Scripts: []string{}}
		for _, other := range list {
			if other["id"] != s["id"] && other["enabled"] == true && slices.Contains(stringList(other["targetUris"]), uri) {
				c.Schedules = append(c.Schedules, scheduleName(other))
			}
		}
		if index != nil {
			_, id, _ := strings.Cut(strings.TrimPrefix(uri, "homey:"), ":")
			u := index.find(id, c.Target, "")
			for _, f := range u.Flows {
				c.Flows = append(c.Flows, fmt.Sprintf("%s (%s)", f.Name, enabledWord(f.Enabled)))
			}
			for _, sc := range u.Scripts {
				c.Scripts = append(c.Scripts, sc.Name)
			}
			// Flows often switch a whole zone ("turn off all lights in …"),
			// including subzones, so the device's zone and its parents count.
			if device, ok := inv.devices[id]; ok {
				seen := map[string]bool{}
				for zoneID := device.Zone; zoneID != "" && !seen[zoneID]; zoneID = inv.zones[zoneID].Parent {
					seen[zoneID] = true
					for _, f := range index.find(zoneID, "", "").Flows {
						c.Flows = append(c.Flows, fmt.Sprintf("%s (%s, via zone %s)", f.Name, enabledWord(f.Enabled), inv.zones[zoneID].Name))
					}
				}
			}
		}
		controls = append(controls, c)
	}
	var events []string
	for _, e := range anyList(s["events"]) {
		events = append(events, eventSummary(e))
	}
	withDefault := map[string]bool{}
	if all, err := readScheduleTargets(); err == nil {
		for _, t := range all {
			if t["defaultState"] != nil {
				withDefault[fmt.Sprint(t["targetUri"])] = true
			}
		}
	}
	noDefault := []string{}
	for _, uri := range targets {
		if !withDefault[uri] {
			noDefault = append(noDefault, inv.targetName(uri))
		}
	}
	out := map[string]any{
		"dryRun": true, "schedule": scheduleName(s), "events": events, "targets": controls,
		"targetsWithoutDefaultState": noDefault,
		"note":                       "When an event ends, a target goes to its default state only if it has one; targetsWithoutDefaultState are left as they are (set one with schedules default-state). Flows that switch the same targets will fight the schedule. Re-run with --yes to enable.",
	}
	if indexErr != nil {
		out["flowsNotSearched"] = indexErr.Error()
	}
	return printJSONValue(out)
}

var schedulesDeleteCmd = &cobra.Command{
	Use: "delete <schedule>", Short: "Delete a schedule (requires --force)",
	Long: `Backs up the schedule and deletes it. Refuses while a flow enables, disables or
checks it. restore recreates a deleted schedule under a new ID.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if force, _ := cmd.Flags().GetBool("force"); !force {
			return fmt.Errorf("deleting a schedule requires --force; it is backed up first")
		}
		list, err := readSchedules()
		if err != nil {
			return err
		}
		found, err := findSchedule(list, args[0])
		if err != nil {
			return err
		}
		id := found["id"].(string)
		current, err := readSchedule(id)
		if err != nil {
			return err
		}
		index, err := loadUsageIndexFunc()
		if err != nil {
			return fmt.Errorf("check which flows use the schedule: %w", err)
		}
		if u := index.find(id, scheduleName(current), ""); len(u.Flows) > 0 {
			names := make([]string, len(u.Flows))
			for i, f := range u.Flows {
				names[i] = f.Name
			}
			return fmt.Errorf("schedule %q is used by flow %s; change those first", scheduleName(current), strings.Join(names, ", "))
		}
		backup, err := backupOneSchedule(current, "delete")
		if err != nil {
			return err
		}
		deleteErr := apiClient.DeleteSchedule(id)
		after, readErr := readSchedules()
		if readErr == nil && !slices.ContainsFunc(after, func(s map[string]any) bool { return s["id"] == id }) {
			return printJSONValue(map[string]any{"deleted": true, "verified": true, "backup": backup, "schedule": scheduleName(current), "undo": "homeyctl schedules restore " + backup})
		}
		if deleteErr != nil {
			return schedulesAPIError("delete schedule "+id+" (backup: "+backup+")", deleteErr)
		}
		return fmt.Errorf("schedule %s still exists after delete (backup: %s)", id, backup)
	},
}

var schedulesRestoreCmd = &cobra.Command{
	Use: "restore <backup.json>", Short: "Make a schedule match a backup",
	Long: `Reads a schedule saved by a schedules write (or schedules get) and writes it
back, enabled state included. A schedule that still exists is backed up and
replaced; a deleted one is recreated, and Homey gives it a new ID, so flows
that enable or disable it must be pointed at the new ID. Use --dry-run first.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		wanted, err := readFlowDocument(args[0])
		if err != nil {
			return err
		}
		id, _ := wanted["id"].(string)
		inv, err := readScheduleInventory()
		if err != nil {
			return err
		}
		if err := requireValidSchedule(wanted, inv); err != nil {
			return err
		}
		list, err := readSchedules()
		if err != nil {
			return err
		}
		exists := slices.ContainsFunc(list, func(s map[string]any) bool { return id != "" && s["id"] == id })
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		if !exists {
			if dryRun {
				return printJSONValue(map[string]any{"dryRun": true, "action": "recreate under a new ID", "schedule": wanted})
			}
			body := writableSchedule(scheduleBody(wanted))
			raw, createErr := apiClient.CreateSchedule(body)
			var created map[string]any
			if createErr == nil {
				_ = json.Unmarshal(raw, &created)
			}
			newID, _ := created["id"].(string)
			if newID == "" {
				return fmt.Errorf("recreate not confirmed (%v); run schedules list before retrying", createErr)
			}
			actual, err := readSchedule(newID)
			if err != nil || !scheduleMatches(body, actual) {
				return fmt.Errorf("schedule recreated as %s but does not read back as the backup; inspect it", newID)
			}
			return printJSONValue(map[string]any{"recreated": true, "verified": true, "oldId": id, "newId": newID, "schedule": actual})
		}
		current, err := readSchedule(id)
		if err != nil {
			return err
		}
		if dryRun {
			return printJSONValue(map[string]any{"dryRun": true, "action": "replace", "before": current, "after": wanted})
		}
		actual, backup, err := writeSchedule(current, wanted, "restore")
		if err != nil {
			return err
		}
		return printJSONValue(map[string]any{"restored": true, "verified": true, "backup": backup, "schedule": actual})
	},
}

func readScheduleTargets() ([]map[string]any, error) {
	raw, err := apiClient.GetScheduleTargets()
	if err != nil {
		return nil, schedulesAPIError("list schedule targets", err)
	}
	var byID map[string]map[string]any
	if err := json.Unmarshal(raw, &byID); err != nil {
		return nil, fmt.Errorf("expected a schedule target map from Homey")
	}
	list := make([]map[string]any, 0, len(byID))
	for _, t := range byID {
		list = append(list, t)
	}
	sort.Slice(list, func(i, j int) bool { return fmt.Sprint(list[i]["targetUri"]) < fmt.Sprint(list[j]["targetUri"]) })
	return list, nil
}

var schedulesTargetsCmd = &cobra.Command{
	Use: "targets", Short: "List controlled targets, their default state and schedules", Args: cobra.NoArgs,
	RunE: func(_ *cobra.Command, _ []string) error {
		targets, err := readScheduleTargets()
		if err != nil {
			return err
		}
		if isJSON() {
			return printJSONValue(targets)
		}
		inv, _ := readScheduleInventory()
		schedules, _ := readSchedules()
		names := map[string]string{}
		for _, s := range schedules {
			names[fmt.Sprint(s["id"])] = scheduleName(s)
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "TARGET\tDEFAULT STATE\tSCHEDULES\tURI")
		for _, t := range targets {
			uri := fmt.Sprint(t["targetUri"])
			name := uri
			if inv != nil {
				name = inv.targetName(uri)
			}
			def := "none (left as is)"
			if t["defaultState"] != nil {
				data, _ := json.Marshal(t["defaultState"])
				def = string(data)
			}
			var used []string
			for _, id := range stringList(t["scheduleIds"]) {
				if names[id] != "" {
					used = append(used, names[id])
				} else {
					used = append(used, id)
				}
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", name, def, strings.Join(used, ", "), uri)
		}
		return w.Flush()
	},
}

var schedulesDefaultStateCmd = &cobra.Command{
	Use: "default-state <device|target-uri> [state.json]", Short: "Set or clear a target's state between events",
	Long: `Sets the state a target goes to when an event ends. Without one (null, the case
for targets added through the API) the target is left as it is. The state has
the same shape as an event's state, e.g. {"capabilities": {"onoff": false}}.
--unset removes it. Homey applies it at the next event end, not right away. The target's current settings are
backed up first and read back.`,
	Args: cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		unset, _ := cmd.Flags().GetBool("unset")
		if unset == (len(args) == 2) {
			return fmt.Errorf("give either a state file or --unset")
		}
		uri := args[0]
		if !strings.HasPrefix(uri, "homey:") {
			d, err := findDevice(uri)
			if err != nil {
				return err
			}
			uri = "homey:device:" + d.ID
		}
		targets, err := readScheduleTargets()
		if err != nil {
			return err
		}
		idx := slices.IndexFunc(targets, func(t map[string]any) bool { return t["targetUri"] == uri })
		if idx < 0 {
			return fmt.Errorf("%s is not controlled by any schedule yet; add it to a schedule first", uri)
		}
		current := targets[idx]
		var state map[string]any
		if !unset {
			if state, err = readFlowDocument(args[1]); err != nil {
				return err
			}
			inv, err := readScheduleInventory()
			if err != nil {
				return err
			}
			var problems []string
			validateScheduleState(uri, state, "default state", inv, func(f string, a ...any) { problems = append(problems, fmt.Sprintf(f, a...)) })
			if len(problems) > 0 {
				return fmt.Errorf("default state is invalid:\n  - %s", strings.Join(problems, "\n  - "))
			}
		}
		if dryRun, _ := cmd.Flags().GetBool("dry-run"); dryRun {
			return printJSONValue(map[string]any{"dryRun": true, "target": uri, "before": current["defaultState"], "after": state})
		}
		data, _ := json.Marshal(current)
		backup, err := backupSchedule("schedule-target-before-default-state", data)
		if err != nil {
			return fmt.Errorf("backup before default-state: %w", err)
		}
		var writeErr error
		if unset {
			writeErr = apiClient.UnsetScheduleTargetDefaultState(uri)
		} else {
			writeErr = apiClient.SetScheduleTargetDefaultState(uri, writableSchedule(state))
		}
		after, readErr := readScheduleTargets()
		if readErr == nil {
			if i := slices.IndexFunc(after, func(t map[string]any) bool { return t["targetUri"] == uri }); i >= 0 {
				got := after[i]["defaultState"]
				if (unset && got == nil) || (!unset && subsetMatches(writableSchedule(state), got)) {
					return printJSONValue(map[string]any{"changed": true, "verified": true, "backup": backup, "target": after[i]})
				}
			}
		}
		if writeErr != nil {
			return schedulesAPIError("set the default state (backup: "+backup+")", writeErr)
		}
		return fmt.Errorf("default state of %s was not verified (backup: %s)", uri, backup)
	},
}

var schedulesStateCmd = &cobra.Command{
	Use: "state", Short: "Show what the scheduler applies right now (raw)", Args: cobra.NoArgs,
	RunE: func(_ *cobra.Command, _ []string) error {
		raw, err := apiClient.GetScheduleState()
		if err != nil {
			return schedulesAPIError("read the scheduler state", err)
		}
		outputJSON(raw)
		return nil
	},
}

var schedulesLogCmd = &cobra.Command{
	Use: "log", Short: "Show the scheduler's recent decisions and writes", Args: cobra.NoArgs,
	Long: `One line per decision: when, why (event start or end, schedule change,
condition), the target and the values Homey intended to write. --json gives
the raw log.`,
	RunE: func(_ *cobra.Command, _ []string) error {
		raw, err := apiClient.GetScheduleLog()
		if err != nil {
			return schedulesAPIError("read the scheduler log", err)
		}
		if isJSON() {
			outputJSON(raw)
			return nil
		}
		var entries []map[string]any
		if err := json.Unmarshal(raw, &entries); err != nil {
			return fmt.Errorf("unexpected scheduler log: %w", err)
		}
		inv, _ := readScheduleInventory()
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "TIME	TRIGGER	REASON	TARGET	WRITES	SCHEDULE")
		for _, e := range entries {
			at := "?"
			if ms, ok := e["recordedAt"].(float64); ok {
				at = time.UnixMilli(int64(ms)).Format("01-02 15:04:05")
			}
			trigger, _ := e["trigger"].(map[string]any)
			target := fmt.Sprint(e["targetUri"])
			if inv != nil {
				target = inv.targetName(target)
			}
			var writes []string
			schedule := ""
			for _, wr := range anyList(e["intendedWrites"]) {
				value := fmt.Sprint(wr["value"])
				if wr["usesDefaultState"] == true {
					value += " (default)"
				}
				// A variable or mood write has no capability.
				if capability, ok := wr["capabilityId"].(string); ok {
					value = capability + "=" + value
				}
				writes = append(writes, value)
				schedule = fmt.Sprint(wr["scheduleName"])
			}
			if active, ok := e["active"].(map[string]any); ok && schedule == "" {
				schedule = fmt.Sprint(active["scheduleName"])
			}
			fmt.Fprintf(w, "%s\t%v\t%v\t%s\t%s\t%s\n", at, trigger["type"], e["reason"], target, strings.Join(writes, " "), schedule)
		}
		return w.Flush()
	},
}

func init() {
	rootCmd.AddCommand(schedulesCmd)
	schedulesCmd.AddCommand(schedulesListCmd, schedulesGetCmd, schedulesCreateCmd, schedulesUpdateCmd,
		schedulesEnableCmd, schedulesDisableCmd, schedulesDeleteCmd, schedulesRestoreCmd,
		schedulesTargetsCmd, schedulesDefaultStateCmd, schedulesStateCmd, schedulesLogCmd)
	schedulesCreateCmd.Flags().Bool("apply", false, "Create the disabled schedule after validation")
	schedulesUpdateCmd.Flags().Bool("dry-run", false, "Show the schedule before and after without writing")
	schedulesEnableCmd.Flags().Bool("yes", false, "Enable the schedule; without it, only show what enabling does")
	schedulesDeleteCmd.Flags().Bool("force", false, "Confirm deletion (the schedule is backed up first)")
	schedulesRestoreCmd.Flags().Bool("dry-run", false, "Show what would be written")
	schedulesDefaultStateCmd.Flags().Bool("unset", false, "Return the target to its class default")
	schedulesDefaultStateCmd.Flags().Bool("dry-run", false, "Show the change without writing")
}
