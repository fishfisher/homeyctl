package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPDiscoveryAndUntrustedArguments(t *testing.T) {
	var calls [][]string
	s := New("test", func(ctx context.Context, args ...string) (json.RawMessage, error) {
		calls = append(calls, args)
		return json.RawMessage(`{"device-1":{"name":"Lamp"}}`), nil
	}, map[string]string{"workflow": "test guide"})
	ctx := context.Background()
	a, b := mcp.NewInMemoryTransports()
	serverSession, err := s.Connect(ctx, a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer serverSession.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	list, err := session.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 10 {
		t.Fatalf("tools: %v, %v", list, err)
	}
	for _, args := range []map[string]any{
		{"resource": "auth"},
		{"resource": "flows", "id": "--help"},
		{"resource": "homeyscript"},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "homey_read", Arguments: args})
		if err == nil && !result.IsError {
			t.Fatalf("unsafe input accepted: %v", args)
		}
	}
	if len(calls) != 0 {
		t.Fatal("rejected arguments reached the CLI")
	}
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "homey_read", Arguments: map[string]any{"resource": "devices"}})
	if err != nil || result.IsError || !reflect.DeepEqual(calls, [][]string{{"devices", "list"}}) {
		t.Fatalf("read failed: %v, %v, %v", result, err, calls)
	}
	calls = nil
	for _, args := range []map[string]any{{"resource": "heating_plans", "id": "Bad"}, {"resource": "heating_schedule"}} {
		if result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "homey_read", Arguments: args}); err != nil || result.IsError {
			t.Fatalf("heating read failed: %v, %v", result, err)
		}
	}
	if !reflect.DeepEqual(calls, [][]string{{"heating", "get", "Bad"}, {"heating", "schedule"}}) {
		t.Fatalf("heating reads: %v", calls)
	}
}

func TestCreateValidatesBeforeWritingAndForcesAIDraft(t *testing.T) {
	for _, valid := range []bool{true, false} {
		t.Run(fmt.Sprint(valid), func(t *testing.T) {
			var calls [][]string
			b := &bridge{run: func(ctx context.Context, args ...string) (json.RawMessage, error) {
				calls = append(calls, args)
				if args[1] == "validate" && !valid {
					return nil, fmt.Errorf("missing card")
				}
				return json.RawMessage(`{}`), nil
			}}
			_, err := b.create(context.Background(), CreateInput{Flow: map[string]any{"name": "draft", "cards": map[string]any{}, "enabled": true}})
			if !valid {
				if err == nil || len(calls) != 2 {
					t.Fatalf("invalid document was written: %v %v", calls, err)
				}
				return
			}
			if err != nil || len(calls) != 3 || calls[0][1] != "layout" || calls[1][3] != "--online" || calls[2][1] != "create" || calls[2][3] != "--ai" {
				t.Fatalf("unexpected create sequence: %v, %v", calls, err)
			}
		})
	}
}

func TestUpdateApprovalBindsCurrentStateAndPayload(t *testing.T) {
	current := map[string]any{"id": "flow-1", "name": "before", "enabled": false}
	payload := map[string]any{"name": "after", "enabled": false}
	writes := 0
	b := &bridge{run: func(ctx context.Context, args ...string) (json.RawMessage, error) {
		switch args[1] {
		case "get":
			return json.Marshal(current)
		case "update":
			if contains(args, "--dry-run") {
				return json.Marshal(map[string]any{"payload": payload})
			}
			writes++
			return json.RawMessage(`{"backup":"private-backup.json"}`), nil
		case "validate":
			return json.RawMessage(`{"errors":[]}`), nil
		}
		return nil, fmt.Errorf("unexpected command: %v", args)
	}}
	in := UpdateInput{ID: "flow-1", Patch: map[string]any{"name": "after"}}
	_, _, approval, err := b.updatePlan(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	apply := ApplyInput{ID: in.ID, Patch: in.Patch, Approval: approval}
	current["name"] = "changed elsewhere"
	if _, err := b.apply(context.Background(), apply); err == nil || writes != 0 {
		t.Fatal("stale current state was accepted")
	}
	current["name"] = "before"
	payload["name"] = "different change"
	if _, err := b.apply(context.Background(), apply); err == nil || writes != 0 {
		t.Fatal("changed payload was accepted")
	}
	payload["name"] = "after"
	if _, err := b.apply(context.Background(), apply); err != nil || writes != 1 {
		t.Fatalf("reviewed write failed: %v, writes=%d", err, writes)
	}
	payload["enabled"] = true
	if _, _, _, err := b.updatePlan(context.Background(), in); err == nil {
		t.Fatal("disabled flow could be enabled through update")
	}
	current["enabled"] = true
	_, _, approval, err = b.updatePlan(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	apply.Approval = approval
	if _, err := b.apply(context.Background(), apply); err == nil || writes != 1 {
		t.Fatal("active flow write did not require acknowledgement")
	}
	apply.AllowActive = true
	if _, err := b.apply(context.Background(), apply); err != nil || writes != 2 {
		t.Fatalf("authorized active-flow update failed: %v", err)
	}
}

func contains(args []string, value string) bool {
	for _, arg := range args {
		if arg == value {
			return true
		}
	}
	return false
}

func TestHTTPRejectsUnauthenticatedAndBrowserRequests(t *testing.T) {
	s := New("test", nil, nil)
	if _, err := HTTPHandler(s, "short"); err == nil {
		t.Fatal("weak server secret accepted")
	}
	token := strings.Repeat("a", 32)
	handler, err := HTTPHandler(s, token)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	for _, tc := range []struct {
		token, origin string
		want          int
	}{
		{"", "", http.StatusUnauthorized},
		{"wrong", "", http.StatusUnauthorized},
		{token, "https://untrusted.example", http.StatusForbidden},
		{token, "", http.StatusOK},
	} {
		r := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json, text/event-stream")
		if tc.token != "" {
			r.Header.Set("Authorization", "Bearer "+tc.token)
		}
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("HTTP status = %d, want %d: %s", w.Code, tc.want, w.Body.String())
		}
	}
}

func TestProcessOutputLimitAlsoAppliesToIOCopy(t *testing.T) {
	// Hide Reader.WriteTo so io.Copy would use a promoted Buffer.ReadFrom if
	// limitedBuffer accidentally exposed that method and bypassed Write.
	reader := struct{ io.Reader }{strings.NewReader(strings.Repeat("x", 9<<20))}
	var output limitedBuffer
	if _, err := io.Copy(&output, reader); err != nil {
		t.Fatal(err)
	}
	if !output.exceeded || len(output.Bytes()) != 8<<20 {
		t.Fatalf("output limit bypassed: bytes=%d exceeded=%v", len(output.Bytes()), output.exceeded)
	}
}
