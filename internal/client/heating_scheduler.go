package client

import (
	"encoding/json"
	"fmt"
	"regexp"
)

// Heating Scheduler (app.mskg.homey-heating) app API, as served by version
// 2.0.7 (github.com/mskg/homey-heating, src/api). Not wrapped: the debugger
// endpoints, which are refused in released builds.
const (
	schedulerAPI       = "/api/app/app.mskg.homey-heating"
	schedulerPlansPath = schedulerAPI + "/plans"
)

var schedulerPlanID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

func (c *Client) GetHeatingPlans() (json.RawMessage, error) {
	return c.doRequest("GET", schedulerPlansPath, nil)
}

func (c *Client) GetHeatingPlan(id string) (json.RawMessage, error) {
	if !schedulerPlanID.MatchString(id) {
		return nil, fmt.Errorf("invalid Heating Scheduler plan ID")
	}
	return c.doRequest("GET", schedulerPlansPath+"/"+id, nil)
}

// PutHeatingPlan creates or replaces a plan. The app silently drops devices
// and zones it does not know, so callers must read the plan back.
func (c *Client) PutHeatingPlan(id string, plan map[string]any) error {
	if !schedulerPlanID.MatchString(id) {
		return fmt.Errorf("invalid Heating Scheduler plan ID")
	}
	_, err := c.doRequest("PUT", schedulerPlansPath+"/"+id, plan)
	return err
}

func (c *Client) DeleteHeatingPlan(id string) error {
	if !schedulerPlanID.MatchString(id) {
		return fmt.Errorf("invalid Heating Scheduler plan ID")
	}
	_, err := c.doRequest("DELETE", schedulerPlansPath+"/"+id, nil)
	return err
}

// GetHeatingMode returns {"mode": <0-5>}.
func (c *Client) GetHeatingMode() (json.RawMessage, error) {
	return c.doRequest("GET", schedulerAPI+"/mode", nil)
}

func (c *Client) PutHeatingMode(mode int) error {
	_, err := c.doRequest("PUT", schedulerAPI+"/mode", map[string]int{"mode": mode})
	return err
}

// GetHeatingSchedule returns the mode, the next scheduled change and the
// target temperature each device gets from the enabled plans right now.
func (c *Client) GetHeatingSchedule() (json.RawMessage, error) {
	return c.doRequest("GET", schedulerAPI+"/schedule", nil)
}

// GetHeatingZones and GetHeatingDevices list the zones and thermostats the
// app can target ([{id, name, icon}]).
func (c *Client) GetHeatingZones() (json.RawMessage, error) {
	return c.doRequest("GET", schedulerAPI+"/zones", nil)
}

func (c *Client) GetHeatingDevices() (json.RawMessage, error) {
	return c.doRequest("GET", schedulerAPI+"/devices", nil)
}

// ResetHeatingPlans replaces every plan with the app's default plans.
func (c *Client) ResetHeatingPlans() (json.RawMessage, error) {
	return c.doRequest("GET", schedulerAPI+"/resetplans", nil)
}

// GetHeatingSettings returns the app's public settings, including the raw
// plan store under "Plans".
func (c *Client) GetHeatingSettings() (json.RawMessage, error) {
	return c.doRequest("GET", schedulerAPI+"/settings", nil)
}

// PutHeatingSettings writes public settings by their public key, such as
// NotifyModeChange. In 2.0.7 internal keys (PlanConflictPolicy and others)
// are stored under an undefined name, so only public keys take effect.
func (c *Client) PutHeatingSettings(settings map[string]any) error {
	_, err := c.doRequest("PUT", schedulerAPI+"/settings", settings)
	return err
}
