package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

func parseHeatingMode(value string) (int, error) {
	if n, err := strconv.Atoi(value); err == nil && n >= 0 && n < len(heatingModes) {
		return n, nil
	}
	for i, name := range heatingModes {
		if strings.EqualFold(name, value) {
			return i, nil
		}
	}
	var options []string
	for i, name := range heatingModes {
		options = append(options, fmt.Sprintf("%s (%d)", name, i))
	}
	return 0, fmt.Errorf("unknown mode %q; use %s", value, strings.Join(options, ", "))
}

func readHeatingMode() (int, error) {
	raw, err := apiClient.GetHeatingMode()
	if err != nil {
		return 0, heatingAPIError("read mode", err)
	}
	var mode struct {
		Mode *int `json:"mode"`
	}
	if err := json.Unmarshal(raw, &mode); err != nil || mode.Mode == nil {
		return 0, fmt.Errorf("unexpected mode response from Heating Scheduler")
	}
	return *mode.Mode, nil
}

func heatingModeName(mode int) string {
	if mode >= 0 && mode < len(heatingModes) {
		return heatingModes[mode]
	}
	return strconv.Itoa(mode)
}

var heatingModeCmd = &cobra.Command{
	Use: "mode [mode]", Short: "Show or set the global heating mode",
	Long: `Without an argument, shows the mode. With one, sets it by name or number:
Automatic (0), DayAtHome (1), DayAway (2), Sleep (3), Holiday (4) or
OutOfSeason (5). This is the mode the app's «set mode» flow card sets. While
it is not Automatic, enabled plans with an override for it use the override
temperature instead of their schedule.

Setting the mode changes temperatures right away, so without --yes the command
lists which enabled plans get an override and changes nothing.`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		current, err := readHeatingMode()
		if err != nil {
			return err
		}
		if len(args) == 0 {
			if isJSON() {
				return printJSONValue(map[string]any{"mode": current, "name": heatingModeName(current)})
			}
			fmt.Printf("%s (%d)\n", heatingModeName(current), current)
			return nil
		}
		mode, err := parseHeatingMode(args[0])
		if err != nil {
			return err
		}
		if mode == current {
			return printJSONValue(map[string]any{"changed": false, "mode": mode, "name": heatingModeName(mode)})
		}
		if yes, _ := cmd.Flags().GetBool("yes"); !yes {
			plans, err := readHeatingPlans()
			if err != nil {
				return err
			}
			overridden, schedule := []string{}, []string{}
			for _, p := range plans {
				if p["enabled"] != true {
					continue
				}
				overrides, _ := p["overrides"].(map[string]any)
				if o, ok := overrides[heatingModes[mode]].(map[string]any); ok && mode != 0 {
					overridden = append(overridden, fmt.Sprintf("%v %v°", p["name"], o["targetTemperature"]))
				} else {
					schedule = append(schedule, fmt.Sprint(p["name"]))
				}
			}
			if isJSON() {
				return printJSONValue(map[string]any{
					"dryRun": true, "from": heatingModeName(current), "to": heatingModeName(mode),
					"overriddenPlans": overridden, "schedulePlans": schedule,
				})
			}
			fmt.Printf("Mode %s → %s.\n", heatingModeName(current), heatingModeName(mode))
			fmt.Printf("Override temperature: %s\n", orNone(overridden))
			fmt.Printf("Follow their schedule: %s\n", orNone(schedule))
			fmt.Println("Nothing changed. Add --yes to set the mode.")
			return nil
		}
		writeErr := apiClient.PutHeatingMode(mode)
		after, err := readHeatingMode()
		if err == nil && after == mode {
			return printJSONValue(map[string]any{"changed": true, "verified": true, "from": heatingModeName(current), "mode": mode, "name": heatingModeName(mode)})
		}
		if writeErr != nil {
			return heatingAPIError("set mode", writeErr)
		}
		return fmt.Errorf("mode is %s after the write, not %s", heatingModeName(after), heatingModeName(mode))
	},
}

func orNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}

var heatingScheduleCmd = &cobra.Command{
	Use: "schedule", Short: "Show the temperature each thermostat gets right now", Args: cobra.NoArgs,
	Long: `Shows the global mode, the next scheduled change, and per thermostat the
target from the enabled plans, its measured temperature and the plan that won.
Plans listed as conflicting also target the thermostat.`,
	RunE: func(_ *cobra.Command, _ []string) error {
		raw, err := apiClient.GetHeatingSchedule()
		if err != nil {
			return heatingAPIError("read schedule", err)
		}
		var schedule struct {
			Mode         int        `json:"mode"`
			NextDate     *time.Time `json:"nextDate"`
			Temperatures []struct {
				Device struct {
					Name string `json:"name"`
				} `json:"device"`
				Plan struct {
					Name string `json:"name"`
				} `json:"plan"`
				Target      *float64 `json:"targetTemperature"`
				Temperature *float64 `json:"temperature"`
				Conflicting []struct {
					Name string `json:"name"`
				} `json:"conflictingPlans"`
			} `json:"temperatures"`
		}
		if err := json.Unmarshal(raw, &schedule); err != nil {
			return fmt.Errorf("unexpected schedule response from Heating Scheduler")
		}
		if isJSON() {
			outputJSON(raw)
			return nil
		}
		next := "none"
		if schedule.NextDate != nil {
			next = schedule.NextDate.Local().Format("Mon 15:04")
		}
		fmt.Printf("Mode: %s · next change: %s\n\n", heatingModeName(schedule.Mode), next)
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "THERMOSTAT\tTARGET\tNOW\tPLAN\tALSO TARGETED BY")
		for _, t := range schedule.Temperatures {
			var others []string
			for _, c := range t.Conflicting {
				if c.Name != t.Plan.Name {
					others = append(others, c.Name)
				}
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", t.Device.Name, degrees(t.Target), degrees(t.Temperature), t.Plan.Name, strings.Join(others, ", "))
		}
		return w.Flush()
	},
}

func degrees(v *float64) string {
	if v == nil {
		return "-"
	}
	return strconv.FormatFloat(*v, 'f', -1, 64) + "°"
}

func heatingTargetsCmd(use, short string, get func() (json.RawMessage, error)) *cobra.Command {
	return &cobra.Command{
		Use: use, Short: short, Args: cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			raw, err := get()
			if err != nil {
				return heatingAPIError("list "+use, err)
			}
			var items []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			}
			if err := json.Unmarshal(raw, &items); err != nil {
				return fmt.Errorf("unexpected %s response from Heating Scheduler", use)
			}
			if isJSON() {
				return printJSONValue(items)
			}
			w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "NAME\tID")
			for _, item := range items {
				fmt.Fprintf(w, "%s\t%s\n", item.Name, item.ID)
			}
			return w.Flush()
		},
	}
}

// heatingNotifySettings are the settings the app's own API can change. Its
// other settings (conflict and temperature policy, timing) are stored under
// an undefined key by PUT /settings in 2.0.7, and the rest are the raw plan
// store and remote logging.
var heatingNotifySettings = []struct{ key, about string }{
	{"NotifyModeChange", "timeline entry when the mode changes"},
	{"NotifySetSuccess", "timeline entry when a temperature is set"},
	{"NotifySetError", "timeline entry when setting a temperature fails"},
}

func readHeatingNotifySettings() (map[string]bool, error) {
	raw, err := apiClient.GetHeatingSettings()
	if err != nil {
		return nil, heatingAPIError("read settings", err)
	}
	var all map[string]any
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, fmt.Errorf("unexpected settings response from Heating Scheduler")
	}
	out := map[string]bool{}
	for _, s := range heatingNotifySettings {
		value, ok := all[s.key].(bool)
		out[s.key] = value || !ok // the app defaults each to true
	}
	return out, nil
}

var heatingSettingsCmd = &cobra.Command{
	Use: "settings", Short: "Show Heating Scheduler's notification settings", Args: cobra.NoArgs,
	RunE: func(_ *cobra.Command, _ []string) error {
		values, err := readHeatingNotifySettings()
		if err != nil {
			return err
		}
		if isJSON() {
			return printJSONValue(values)
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "SETTING\tVALUE\tWHAT")
		for _, s := range heatingNotifySettings {
			fmt.Fprintf(w, "%s\t%v\t%s\n", s.key, values[s.key], s.about)
		}
		return w.Flush()
	},
}

var heatingSettingsSetCmd = &cobra.Command{
	Use: "set <setting> <true|false>", Short: "Change a notification setting", Args: cobra.ExactArgs(2),
	Long: `Changes NotifyModeChange, NotifySetSuccess or NotifySetError and reads it back.`,
	RunE: func(_ *cobra.Command, args []string) error {
		key := ""
		for _, s := range heatingNotifySettings {
			if strings.EqualFold(s.key, args[0]) {
				key = s.key
			}
		}
		if key == "" {
			return fmt.Errorf("unknown setting %q; use NotifyModeChange, NotifySetSuccess or NotifySetError", args[0])
		}
		value, err := strconv.ParseBool(args[1])
		if err != nil {
			return fmt.Errorf("value must be true or false")
		}
		before, err := readHeatingNotifySettings()
		if err != nil {
			return err
		}
		writeErr := apiClient.PutHeatingSettings(map[string]any{key: value})
		after, err := readHeatingNotifySettings()
		if err == nil && after[key] == value {
			return printJSONValue(map[string]any{"setting": key, "from": before[key], "value": value, "verified": true})
		}
		if writeErr != nil {
			return heatingAPIError("change "+key, writeErr)
		}
		return fmt.Errorf("%s was not changed", key)
	},
}

func init() {
	heatingCmd.AddCommand(heatingModeCmd, heatingScheduleCmd, heatingSettingsCmd,
		heatingTargetsCmd("zones", "List the zones plans can target", func() (json.RawMessage, error) { return apiClient.GetHeatingZones() }),
		heatingTargetsCmd("devices", "List the thermostats plans can target", func() (json.RawMessage, error) { return apiClient.GetHeatingDevices() }))
	heatingSettingsCmd.AddCommand(heatingSettingsSetCmd)
	heatingModeCmd.Flags().Bool("yes", false, "Set the mode; without it, only show what changes")
}
