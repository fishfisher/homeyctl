package client

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
)

// Homey Schedules (ManagerSchedules, firmware 13.6.0 and later). The server
// validates the JSON shape but not references: it stores schedules for
// devices that do not exist and capabilities a device lacks, and it assigns
// its own ID on create. Not wrapped: debug/time, which moves the scheduler's
// clock for every schedule on the Homey.
const schedulesAPI = "/api/manager/schedules"

var scheduleID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

func checkScheduleID(id string) error {
	if !scheduleID.MatchString(id) {
		return fmt.Errorf("invalid schedule ID")
	}
	return nil
}

// GetSchedules returns every schedule keyed by ID.
func (c *Client) GetSchedules() (json.RawMessage, error) {
	return c.doRequest("GET", schedulesAPI+"/schedule", nil)
}

func (c *Client) GetSchedule(id string) (json.RawMessage, error) {
	if err := checkScheduleID(id); err != nil {
		return nil, err
	}
	return c.doRequest("GET", schedulesAPI+"/schedule/"+id, nil)
}

// CreateSchedule stores a new schedule and returns it with the ID Homey chose.
func (c *Client) CreateSchedule(schedule map[string]any) (json.RawMessage, error) {
	return c.doRequest("POST", schedulesAPI+"/schedule", schedule)
}

func (c *Client) UpdateSchedule(id string, schedule map[string]any) (json.RawMessage, error) {
	if err := checkScheduleID(id); err != nil {
		return nil, err
	}
	return c.doRequest("PUT", schedulesAPI+"/schedule/"+id, schedule)
}

func (c *Client) DeleteSchedule(id string) error {
	if err := checkScheduleID(id); err != nil {
		return err
	}
	_, err := c.doRequest("DELETE", schedulesAPI+"/schedule/"+id, nil)
	return err
}

// GetScheduleState returns what the scheduler is applying right now.
func (c *Client) GetScheduleState() (json.RawMessage, error) {
	return c.doRequest("GET", schedulesAPI+"/state", nil)
}

// GetScheduleTargets returns every device, mood or variable a schedule
// controls, with its default state (the state between events; null means
// Homey's default for the device class) and the schedules that use it.
func (c *Client) GetScheduleTargets() (json.RawMessage, error) {
	return c.doRequest("GET", schedulesAPI+"/scheduletarget", nil)
}

func (c *Client) SetScheduleTargetDefaultState(targetURI string, state map[string]any) error {
	_, err := c.doRequest("PUT", schedulesAPI+"/scheduletarget/"+url.PathEscape(targetURI)+"/default-state", state)
	return err
}

func (c *Client) UnsetScheduleTargetDefaultState(targetURI string) error {
	_, err := c.doRequest("DELETE", schedulesAPI+"/scheduletarget/"+url.PathEscape(targetURI)+"/default-state", nil)
	return err
}

// GetScheduleLog returns the scheduler's recent decisions.
func (c *Client) GetScheduleLog() (json.RawMessage, error) {
	return c.doRequest("GET", schedulesAPI+"/debug/log", nil)
}
