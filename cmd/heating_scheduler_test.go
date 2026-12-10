package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	testPlanID    = "11111111-1111-4111-8111-111111111111"
	testHeatID    = "22222222-2222-4222-8222-222222222222"
	testAppPath   = "/api/app/app.mskg.homey-heating"
	testPlansPath = testAppPath + "/plans"
	testHeatDraft = `{"id":"` + testPlanID + `","name":"Hall draft","enabled":false,"devices":["` + testHeatID + `"],"zones":[],"schedule":[{"day":1,"hour":6,"minute":0,"targetTemperature":22}]}`
)

func TestHeatingDraftLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name                                                string
		apply, failBackup, timeoutAfterWrite, droppedDevice bool
		wantWrites                                          int
		wantErr                                             string
	}{
		{name: "read-only preview"},
		{name: "backup failure", apply: true, failBackup: true, wantErr: "backup before draft"},
		{name: "create and verify", apply: true, wantWrites: 1},
		{name: "failed write response but saved", apply: true, timeoutAfterWrite: true, wantWrites: 1},
		{name: "device stripped by app", apply: true, droppedDevice: true, wantWrites: 1, wantErr: "not verified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var saved map[string]any
			writes, backedUp := 0, false
			testFlowServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET " + testPlansPath:
					if saved == nil {
						fmt.Fprint(w, `[]`)
					} else {
						_ = json.NewEncoder(w).Encode([]map[string]any{saved})
					}
				case "GET " + testAppPath + "/zones":
					fmt.Fprint(w, `[]`)
				case "GET " + testAppPath + "/devices":
					fmt.Fprintf(w, `[{"id":%q,"name":"Hall"}]`, testHeatID)
				case "GET /api/manager/devices/device/" + testHeatID:
					fmt.Fprintf(w, `{"id":%q,"capabilities":["target_temperature"],"capabilitiesObj":{"target_temperature":{"min":5,"max":30,"setable":true}}}`, testHeatID)
				case "PUT " + testPlansPath + "/" + testPlanID:
					writes++
					if !backedUp {
						t.Error("write before backup")
					}
					if err := json.NewDecoder(r.Body).Decode(&saved); err != nil {
						t.Error(err)
					}
					if saved["enabled"] != false {
						t.Error("draft was not disabled")
					}
					if tc.droppedDevice {
						saved["devices"] = []any{}
					}
					if tc.timeoutAfterWrite {
						w.WriteHeader(http.StatusGatewayTimeout)
					}
					fmt.Fprint(w, `{}`)
				case "GET " + testPlansPath + "/" + testPlanID:
					_ = json.NewEncoder(w).Encode(saved)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(404)
				}
			})
			old := backupHeatingPlans
			t.Cleanup(func() { backupHeatingPlans = old; _ = heatingDraftCmd.Flags().Set("apply", "false") })
			backupHeatingPlans = func(_ string, original json.RawMessage) (string, error) {
				if tc.failBackup {
					return "", errors.New("disk full")
				}
				if string(original) != "[]" {
					t.Errorf("unexpected backup: %s", original)
				}
				backedUp = true
				return "/test/backup.json", nil
			}
			file := filepath.Join(t.TempDir(), "plan.json")
			if err := os.WriteFile(file, []byte(testHeatDraft), 0o600); err != nil {
				t.Fatal(err)
			}
			_ = heatingDraftCmd.Flags().Set("apply", fmt.Sprint(tc.apply))
			err := heatingDraftCmd.RunE(heatingDraftCmd, []string{file})
			if (tc.wantErr == "" && err != nil) || (tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr))) {
				t.Fatalf("got error %v; want %q", err, tc.wantErr)
			}
			if tc.apply && tc.wantErr == "" {
				if err := heatingDraftCmd.RunE(heatingDraftCmd, []string{file}); err != nil {
					t.Fatal(err)
				}
			}
			if writes != tc.wantWrites {
				t.Fatalf("writes = %d, want %d", writes, tc.wantWrites)
			}
		})
	}
}

func TestHeatingDraftRejectsUnsafeInput(t *testing.T) {
	for _, body := range []string{
		strings.Replace(testHeatDraft, `"enabled":false`, `"enabled":true`, 1),
		strings.Replace(testHeatDraft, `"zones":[]`, `"zones":["zone"]`, 1),
		strings.Replace(testHeatDraft, `"zones":[]`, `"zones":[],"thermostatMode":7`, 1),
		strings.Replace(testHeatDraft, `"day":1`, `"day":7`, 1),
		strings.Replace(testHeatDraft, `"zones":[]`, `"zones":[],"overrides":{"Holiday":{"targetTemperature":"22"}}`, 1),
	} {
		var doc map[string]any
		if err := json.Unmarshal([]byte(body), &doc); err != nil {
			t.Fatal(err)
		}
		if err := validateHeatingPlan(doc, true); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}

func TestHeatingDraftRefusesOverwriteAndDuplicateName(t *testing.T) {
	var draft map[string]any
	if err := json.Unmarshal([]byte(testHeatDraft), &draft); err != nil {
		t.Fatal(err)
	}
	for _, existing := range []map[string]any{
		{"id": testPlanID, "name": "Hall draft", "enabled": true},
		{"id": "other", "name": " hall draft "},
	} {
		if _, err := findHeatingDraft([]map[string]any{existing}, draft); err == nil {
			t.Errorf("accepted conflict %v", existing)
		}
	}
}

func TestHeatingTargetNow(t *testing.T) {
	var plan map[string]any
	if err := json.Unmarshal([]byte(`{"schedule":[
		{"day":1,"hour":6,"minute":0,"targetTemperature":22},
		{"day":1,"hour":22,"minute":0,"targetTemperature":18},
		{"day":5,"hour":6,"minute":0,"targetTemperature":21}],
		"overrides":{"Holiday":{"targetTemperature":16}}}`), &plan); err != nil {
		t.Fatal(err)
	}
	monday := time.Date(2026, 12, 7, 0, 0, 0, 0, time.Local)
	for _, tc := range []struct {
		at   time.Time
		mode int
		want float64
	}{
		{monday.Add(7 * time.Hour), 0, 22},
		{monday.Add(23 * time.Hour), 0, 18},
		{monday.Add(5 * time.Hour), 0, 21}, // before Monday 06:00: Friday's point still applies
		{monday.AddDate(0, 0, -1), 0, 21},  // Sunday wraps to Friday
		{monday.Add(7 * time.Hour), 4, 16}, // Holiday override
		{monday.Add(7 * time.Hour), 1, 22}, // DayAtHome without override follows the schedule
	} {
		_, got := heatingTargetNow(plan, tc.mode, tc.at)
		if got == nil || *got != tc.want {
			t.Errorf("%s mode %d: got %v, want %v", tc.at.Format("Mon 15:04"), tc.mode, got, tc.want)
		}
	}
}

func TestHeatingRestoreBacksUpThenMatchesBackup(t *testing.T) {
	keep := map[string]any{
		"id": testPlanID, "name": "Hall", "enabled": true, "zones": []any{}, "devices": []any{testHeatID},
		"schedule": []any{map[string]any{"day": 1.0, "hour": 6.0, "minute": 0.0, "targetTemperature": 22.0}},
	}
	changed := map[string]any{}
	for k, v := range keep {
		changed[k] = v
	}
	changed["enabled"] = false
	extra := map[string]any{"id": "33333333-3333-4333-8333-333333333333", "name": "Extra", "enabled": false, "schedule": []any{}}
	stored := map[string]map[string]any{testPlanID: changed, extra["id"].(string): extra}
	backedUp := false
	testFlowServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == testPlansPath:
			list := []map[string]any{}
			for _, p := range stored {
				list = append(list, p)
			}
			_ = json.NewEncoder(w).Encode(list)
		case r.URL.Path == testAppPath+"/zones":
			fmt.Fprint(w, `[]`)
		case r.URL.Path == testAppPath+"/devices":
			fmt.Fprintf(w, `[{"id":%q}]`, testHeatID)
		case r.URL.Path == "/api/manager/devices/device/"+testHeatID:
			fmt.Fprintf(w, `{"id":%q,"capabilities":["target_temperature"]}`, testHeatID)
		case strings.HasPrefix(r.URL.Path, testPlansPath+"/"):
			if !backedUp {
				t.Error("write before backup")
			}
			id := strings.TrimPrefix(r.URL.Path, testPlansPath+"/")
			if r.Method == "DELETE" {
				delete(stored, id)
			} else {
				var p map[string]any
				_ = json.NewDecoder(r.Body).Decode(&p)
				stored[id] = p
			}
			fmt.Fprint(w, `"OK"`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	})
	old := backupHeatingPlans
	t.Cleanup(func() { backupHeatingPlans = old })
	backupHeatingPlans = func(_ string, _ json.RawMessage) (string, error) { backedUp = true; return "/test/backup.json", nil }
	data, _ := json.Marshal([]any{keep})
	file := filepath.Join(t.TempDir(), "backup.json")
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := heatingRestoreCmd.RunE(heatingRestoreCmd, []string{file}); err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || stored[testPlanID]["enabled"] != true {
		t.Fatalf("plans after restore: %v", stored)
	}
}
