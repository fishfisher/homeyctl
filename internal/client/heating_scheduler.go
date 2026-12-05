package client

import (
	"encoding/json"
	"fmt"
	"regexp"
)

const schedulerPlansPath = "/api/app/app.mskg.homey-heating/plans"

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

func (c *Client) PutHeatingPlan(id string, plan map[string]any) error {
	if !schedulerPlanID.MatchString(id) {
		return fmt.Errorf("invalid Heating Scheduler plan ID")
	}
	_, err := c.doRequest("PUT", schedulerPlansPath+"/"+id, plan)
	return err
}
