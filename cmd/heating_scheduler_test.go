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
)

const (
	testPlanID    = "11111111-1111-4111-8111-111111111111"
	testHeatID    = "22222222-2222-4222-8222-222222222222"
	testPlansPath = "/api/app/app.mskg.homey-heating/plans"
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
		if err := validateHeatingDraft(doc); err == nil {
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
