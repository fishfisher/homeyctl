package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/fishfisher/homeyctl/internal/config"
	"github.com/spf13/cobra"
)

const localKeyOption = "require-local-key"

func loadExplicitLocalKey() (*config.Config, error) {
	address := strings.TrimSpace(os.Getenv("HOMEY_LOCAL_ADDRESS"))
	token := strings.TrimSpace(os.Getenv("HOMEY_LOCAL_TOKEN"))
	if address == "" || token == "" {
		return nil, fmt.Errorf("--%s requires both HOMEY_LOCAL_ADDRESS and HOMEY_LOCAL_TOKEN; no saved or cloud credentials will be used", localKeyOption)
	}
	cfg := &config.Config{
		Mode:          "local",
		Local:         config.LocalConfig{Address: address, Token: token},
		NoUpdateCheck: true,
	}
	if err := cfg.ValidateEndpoint(); err != nil {
		return nil, err
	}
	return cfg, nil
}

type accessResult struct {
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

func summarizeReadAccess(err error) accessResult {
	if err == nil {
		return accessResult{Status: "read_confirmed"}
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "missing scopes"), strings.Contains(msg, "status 403"), strings.Contains(msg, "status 401"):
		return accessResult{Status: "read_denied", Detail: "the selected credential was rejected"}
	case strings.Contains(msg, "status 404"):
		return accessResult{Status: "unavailable", Detail: "endpoint not found on this Homey"}
	default:
		return accessResult{Status: "unknown", Detail: "could not complete the read probe"}
	}
}

func reportFlowWriteScope(scopes []string, err error) accessResult {
	if err != nil || scopes == nil {
		return accessResult{Status: "unknown", Detail: "credential did not report scopes; no write was attempted"}
	}
	_, missing := grantableScopes([]string{"homey.flow"}, scopes)
	if len(missing) != 0 {
		return accessResult{Status: "scope_missing", Detail: "homey.flow was not reported"}
	}
	return accessResult{Status: "scope_reported", Detail: "homey.flow is reported; no write was attempted"}
}

var accessCmd = &cobra.Command{
	Use: "access", Short: "Check the active Homey connection without changing permissions",
}

var accessCheckCmd = &cobra.Command{
	Use: "check", Short: "Report Flow and Heating Scheduler access using read-only probes",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		_, flowErr := apiClient.GetAdvancedFlows()
		_, heatingErr := readHeatingPlans()
		scopes, scopeErr := apiClient.GetSessionScopes()
		local, _ := cmd.Flags().GetBool(localKeyOption)
		results := map[string]accessResult{
			"advancedFlowRead":  summarizeReadAccess(flowErr),
			"advancedFlowWrite": reportFlowWriteScope(scopes, scopeErr),
			"heatingPlanRead":   summarizeReadAccess(heatingErr),
			"heatingPlanWrite":  {Status: "unknown", Detail: "read access does not prove app write access"},
		}
		if isJSON() {
			return printJSONValue(map[string]any{
				"connectionMode": cfg.EffectiveMode(), "explicitLocalKey": local,
				"writesAttempted": false, "checks": results,
			})
		}
		for _, key := range []string{"advancedFlowRead", "advancedFlowWrite", "heatingPlanRead", "heatingPlanWrite"} {
			check := results[key]
			fmt.Fprintf(cmd.OutOrStdout(), "%s: %s", key, check.Status)
			if check.Detail != "" {
				fmt.Fprintf(cmd.OutOrStdout(), " (%s)", check.Detail)
			}
			fmt.Fprintln(cmd.OutOrStdout())
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(accessCmd)
	accessCmd.AddCommand(accessCheckCmd)
	for _, group := range []*cobra.Command{accessCmd, flowsCmd, heatingCmd} {
		group.PersistentFlags().Bool(localKeyOption, false, "Only use the explicit local address and key from the environment; never use saved credentials")
	}
}
