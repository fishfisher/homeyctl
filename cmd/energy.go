package cmd

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/rodaine/table"
	"github.com/spf13/cobra"
)

var energyCmd = &cobra.Command{
	Use:   "energy",
	Short: "Manage energy",
	Long:  `View Homey energy usage, reports, and electricity prices.`,
}

var energyLiveCmd = &cobra.Command{
	Use:   "live",
	Short: "Show live energy usage",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := apiClient.GetEnergyLive()
		if err != nil {
			return err
		}

		if isJSON() {
			outputJSON(data)
			return nil
		}

		var report struct {
			ZoneName       string               `json:"zoneName"`
			TotalConsumed  struct{ W *float64 } `json:"totalConsumed"`
			TotalGenerated struct{ W *float64 } `json:"totalGenerated"`
			Items          []struct {
				Type   string  `json:"type"`
				ID     string  `json:"id"`
				Name   *string `json:"name"`
				Values struct {
					W *float64 `json:"W"`
				} `json:"values"`
			} `json:"items"`
		}
		if err := json.Unmarshal(data, &report); err != nil {
			return fmt.Errorf("failed to parse energy data: %w", err)
		}

		color.New(color.Bold).Printf("Zone: %s\n", report.ZoneName)
		if report.TotalConsumed.W != nil {
			fmt.Printf("Total consumed: %.1f W\n", *report.TotalConsumed.W)
		}
		if report.TotalGenerated.W != nil && *report.TotalGenerated.W > 0 {
			fmt.Printf("Total generated: %.1f W\n", *report.TotalGenerated.W)
		}
		fmt.Println()

		headerFmt := color.New(color.FgCyan, color.Underline).SprintfFunc()
		tbl := table.New("Device", "Power (W)")
		tbl.WithHeaderFormatter(headerFmt)
		for _, item := range report.Items {
			if item.Type == "device" && item.Name != nil && item.Values.W != nil {
				tbl.AddRow(*item.Name, fmt.Sprintf("%.1f", *item.Values.W))
			}
		}
		tbl.Print()
		return nil
	},
}

var energyReportCmd = &cobra.Command{
	Use:   "report [day|week|month]",
	Short: "Show energy report",
	Long: `Show energy consumption report for a period.

Periods:
  day   - Daily report (default: today)
  week  - Weekly report
  month - Monthly report

Examples:
  homeyctl energy report day
  homeyctl energy report day --date 2025-01-10
  homeyctl energy report week
  homeyctl energy report month --date 2025-01`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		period := "day"
		if len(args) > 0 {
			period = args[0]
		}
		date, _ := cmd.Flags().GetString("date")

		// Default to current period
		if date == "" {
			now := time.Now()
			switch period {
			case "day":
				date = now.Format("2006-01-02")
			case "week":
				year, week := now.ISOWeek()
				date = fmt.Sprintf("%d-W%02d", year, week)
			case "month":
				date = now.Format("2006-01")
			}
		}

		var data json.RawMessage
		var err error

		switch period {
		case "day":
			data, err = apiClient.GetEnergyReportDay(date)
		case "week":
			data, err = apiClient.GetEnergyReportWeek(date)
		case "month":
			data, err = apiClient.GetEnergyReportMonth(date)
		default:
			return fmt.Errorf("invalid period: %s (use: day, week, month)", period)
		}

		if err != nil {
			return err
		}

		if isJSON() {
			outputJSON(data)
			return nil
		}

		return printEnergyReportTable(data, period, date)
	},
}

type deviceEnergy struct {
	Name   string   `json:"name"`
	Period *float64 `json:"period"`
	Total  *float64 `json:"total"`
}

func printEnergyReportTable(data json.RawMessage, period, date string) error {
	var report struct {
		Date        string `json:"date"`
		Electricity struct {
			ConsumedPeriod  *float64 `json:"consumedPeriod"`
			GeneratedPeriod *float64 `json:"generatedPeriod"`
			ImportedPeriod  *float64 `json:"importedPeriod"`
			Devices         struct {
				Consumed         map[string]deviceEnergy `json:"consumed"`
				EVChargerCharged map[string]deviceEnergy `json:"evChargerCharged"`
				Imported         map[string]deviceEnergy `json:"imported"`
			} `json:"devices"`
		} `json:"electricity"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		outputJSON(data)
		return nil
	}

	color.New(color.Bold).Printf("Energy Report: %s (%s)\n", report.Date, period)
	fmt.Println()

	if report.Electricity.ConsumedPeriod != nil {
		fmt.Printf("Total consumed: %.2f kWh\n", *report.Electricity.ConsumedPeriod)
	}
	if report.Electricity.ImportedPeriod != nil {
		fmt.Printf("Total imported: %.2f kWh\n", *report.Electricity.ImportedPeriod)
	}
	if report.Electricity.GeneratedPeriod != nil && *report.Electricity.GeneratedPeriod > 0 {
		fmt.Printf("Total generated: %.2f kWh\n", *report.Electricity.GeneratedPeriod)
	}

	headerFmt := color.New(color.FgCyan, color.Underline).SprintfFunc()

	// Show consumed devices
	if len(report.Electricity.Devices.Consumed) > 0 {
		fmt.Println()
		color.New(color.Bold).Println("Devices:")
		tbl := table.New("Device", "Period", "Total")
		tbl.WithHeaderFormatter(headerFmt)
		for _, d := range report.Electricity.Devices.Consumed {
			periodStr := "-"
			totalStr := "-"
			if d.Period != nil {
				periodStr = fmt.Sprintf("%.2f kWh", *d.Period)
			}
			if d.Total != nil {
				totalStr = fmt.Sprintf("%.2f kWh", *d.Total)
			}
			tbl.AddRow(d.Name, periodStr, totalStr)
		}
		tbl.Print()
	}

	// Show EV chargers separately if present
	if len(report.Electricity.Devices.EVChargerCharged) > 0 {
		fmt.Println()
		color.New(color.Bold).Println("EV Chargers:")
		tbl := table.New("Charger", "Period", "Total")
		tbl.WithHeaderFormatter(headerFmt)
		for _, d := range report.Electricity.Devices.EVChargerCharged {
			periodStr := "-"
			totalStr := "-"
			if d.Period != nil {
				periodStr = fmt.Sprintf("%.2f kWh", *d.Period)
			}
			if d.Total != nil {
				totalStr = fmt.Sprintf("%.2f kWh", *d.Total)
			}
			tbl.AddRow(d.Name, periodStr, totalStr)
		}
		tbl.Print()
	}

	return nil
}

var energyReportYearCmd = &cobra.Command{
	Use:   "year [year]",
	Short: "Show yearly energy report",
	Long: `Show energy consumption report for a year.

Examples:
  homeyctl energy report year         # Current year
  homeyctl energy report year 2024    # Specific year`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		year := time.Now().Format("2006")
		if len(args) > 0 {
			year = args[0]
		}

		data, err := apiClient.GetEnergyReportYear(year)
		if err != nil {
			return err
		}

		if isJSON() {
			outputJSON(data)
			return nil
		}

		var report struct {
			Date        string `json:"date"`
			Electricity struct {
				ConsumedPeriod  *float64 `json:"consumedPeriod"`
				GeneratedPeriod *float64 `json:"generatedPeriod"`
				ImportedPeriod  *float64 `json:"importedPeriod"`
			} `json:"electricity"`
		}
		if err := json.Unmarshal(data, &report); err != nil {
			outputJSON(data)
			return nil
		}

		color.New(color.Bold).Printf("Energy Report: Year %s\n\n", year)
		if report.Electricity.ConsumedPeriod != nil {
			fmt.Printf("Total consumed: %.2f kWh\n", *report.Electricity.ConsumedPeriod)
		}
		if report.Electricity.ImportedPeriod != nil {
			fmt.Printf("Total imported: %.2f kWh\n", *report.Electricity.ImportedPeriod)
		}
		if report.Electricity.GeneratedPeriod != nil && *report.Electricity.GeneratedPeriod > 0 {
			fmt.Printf("Total generated: %.2f kWh\n", *report.Electricity.GeneratedPeriod)
		}
		return nil
	},
}

var energyDeleteCmd = &cobra.Command{
	Use:   "delete",
	Short: "Delete all energy reports",
	Long: `Delete all stored energy reports and data.

WARNING: This permanently deletes all energy history.

Example:
  homeyctl energy delete --force`,
	RunE: func(cmd *cobra.Command, args []string) error {
		force, _ := cmd.Flags().GetBool("force")
		if !force {
			return fmt.Errorf("use --force to confirm deletion of all energy reports")
		}

		if err := apiClient.DeleteEnergyReports(); err != nil {
			return err
		}

		color.Green("Deleted all energy reports")
		return nil
	},
}

var energyCurrencyCmd = &cobra.Command{
	Use:   "currency",
	Short: "Show energy currency settings",
	RunE: func(cmd *cobra.Command, args []string) error {
		data, err := apiClient.GetEnergyCurrency()
		if err != nil {
			return err
		}

		if isJSON() {
			outputJSON(data)
			return nil
		}

		var currency string
		if err := json.Unmarshal(data, &currency); err != nil {
			outputJSON(data)
			return nil
		}
		fmt.Printf("Energy currency: %s\n", currency)
		return nil
	},
}

var energyPriceDate string

var energyPriceCmd = &cobra.Command{
	Use:   "price",
	Short: "Show the electricity price Homey uses",
	Long: `Show the electricity price Homey uses for cost calculations.

The table lists the zone's spot price per interval as Homey receives it
(excluding VAT). Above it, the command says which price Homey actually uses:
the fixed price, or the spot price run through the formula
(see: homeyctl energy price formula).

Examples:
  homeyctl energy price                    # Today
  homeyctl energy price --date 2026-12-24  # Another day
  homeyctl energy price --json             # Raw response, incl. *PriceWithUserCosts`,
	RunE: func(cmd *cobra.Command, args []string) error {
		date := energyPriceDate
		if date == "" {
			date = time.Now().Format("2006-01-02")
		} else if _, err := time.Parse("2006-01-02", date); err != nil {
			return fmt.Errorf("invalid date: %s (use YYYY-MM-DD)", date)
		}
		data, err := apiClient.GetElectricityPrice(date)
		if err != nil {
			return err
		}

		if isJSON() {
			outputJSON(data)
			return nil
		}

		var prices struct {
			PriceUnit         string   `json:"priceUnit"`
			Average           *float64 `json:"averagePriceWithUserCosts"`
			Lowest            *float64 `json:"lowestPriceWithUserCosts"`
			Highest           *float64 `json:"highestPriceWithUserCosts"`
			PricesPerInterval []struct {
				PeriodStart string  `json:"periodStart"`
				PeriodEnd   string  `json:"periodEnd"`
				Value       float64 `json:"value"`
			} `json:"pricesPerInterval"`
		}
		if err := json.Unmarshal(data, &prices); err != nil {
			outputJSON(data)
			return nil
		}

		color.New(color.Bold).Printf("Electricity prices for %s (%s)\n", date, prices.PriceUnit)
		priceType, fixed, err := currentPriceType()
		if err != nil {
			return err
		}
		formula, err := currentPriceFormula()
		if err != nil {
			return err
		}
		switch priceType {
		case "fixed":
			fmt.Printf("Homey uses the fixed price %.4f %s/kWh. The spot prices below are for reference only.\n", fixed, prices.PriceUnit)
		case "dynamic":
			if formula != "" {
				fmt.Printf("Homey uses the spot price through the formula %s\n", formula)
				if prices.Average != nil && prices.Lowest != nil && prices.Highest != nil {
					fmt.Printf("With the formula: average %.4f, lowest %.4f, highest %.4f %s/kWh\n", *prices.Average, *prices.Lowest, *prices.Highest, prices.PriceUnit)
				}
			} else {
				fmt.Println("Homey uses the spot price below as is (no formula).")
			}
		default:
			fmt.Printf("Price tracking is %s; Homey calculates no costs.\n", priceType)
		}
		fmt.Println()

		now := time.Now()
		headerFmt := color.New(color.FgCyan, color.Underline).SprintfFunc()
		tbl := table.New("Time", "Spot price")
		tbl.WithHeaderFormatter(headerFmt)
		for _, p := range prices.PricesPerInterval {
			start, _ := time.Parse(time.RFC3339, p.PeriodStart)
			end, _ := time.Parse(time.RFC3339, p.PeriodEnd)
			marker := ""
			if now.After(start) && now.Before(end) {
				marker = " <-- now"
			}
			tbl.AddRow(
				fmt.Sprintf("%s-%s", start.Local().Format("15:04"), end.Local().Format("15:04")),
				fmt.Sprintf("%.4f%s", p.Value, marker),
			)
		}
		tbl.Print()
		return nil
	},
}

// currentPriceType returns Homey's price type and, for "fixed", the fixed price.
func currentPriceType() (string, float64, error) {
	data, err := apiClient.GetElectricityPriceType()
	if err != nil {
		return "", 0, err
	}
	var priceType string
	if err := json.Unmarshal(data, &priceType); err != nil {
		return "", 0, fmt.Errorf("failed to parse price type: %w", err)
	}
	if priceType != "fixed" {
		return priceType, 0, nil
	}
	fixedData, err := apiClient.GetElectricityPriceFixed()
	if err != nil {
		return "", 0, err
	}
	var fixed struct {
		Value struct {
			Costs struct {
				UserFixedBase struct {
					Value float64 `json:"value"`
				} `json:"user_fixed_base"`
			} `json:"costs"`
		} `json:"value"`
	}
	if err := json.Unmarshal(fixedData, &fixed); err != nil {
		return "", 0, fmt.Errorf("failed to parse fixed price: %w", err)
	}
	return priceType, fixed.Value.Costs.UserFixedBase.Value, nil
}

// currentPriceFormula returns the stored formula written with "price", or "".
func currentPriceFormula() (string, error) {
	data, err := apiClient.GetElectricityPriceUserCosts()
	if err != nil {
		return "", err
	}
	var stored struct {
		MathExpression string `json:"mathExpression"`
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		return "", fmt.Errorf("failed to parse price formula: %w", err)
	}
	return formulaFromHomey(stored.MathExpression), nil
}

var priceWord = regexp.MustCompile(`\bprice\b`)

// formulaToHomey turns "price * 1.25" into Homey's stored form "{{[[price]] * 1.25}}".
func formulaToHomey(expr string) string {
	expr = strings.TrimSpace(expr)
	expr = strings.TrimSuffix(strings.TrimPrefix(expr, "{{"), "}}")
	if !strings.Contains(expr, "[[price]]") {
		expr = priceWord.ReplaceAllString(expr, "[[price]]")
	}
	return "{{" + strings.TrimSpace(expr) + "}}"
}

// formulaFromHomey turns Homey's stored form back into "price * 1.25".
func formulaFromHomey(stored string) string {
	expr := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(stored), "{{"), "}}")
	return strings.ReplaceAll(expr, "[[price]]", "price")
}

var energyPriceFormulaClear bool

var energyPriceFormulaCmd = &cobra.Command{
	Use:   "formula [expression]",
	Short: "Get or set the formula applied to the dynamic spot price",
	Long: `Get or set the formula Homey applies to the dynamic spot price, the same
as Energy > Dynamic price > Formula in the Homey app.

Write the spot price as "price". It is the zone's spot price per kWh excluding
VAT, so the formula must add VAT, markups and support schemes itself. Homey
evaluates it with mathjs, so min(), max() and vectors work, and "price" may
appear more than once (the Homey app's formula editor only lets you place the
price chip once, so edit such formulas here). A formula without "price" is
not an addition: it becomes the whole price.

The formula is used only while the price type is dynamic
(homeyctl energy price type dynamic).

Examples:
  homeyctl energy price formula                    # Show the formula
  homeyctl energy price formula "price * 1.25"     # Spot price plus 25 % VAT
  homeyctl energy price formula "(price + 0.05) * 1.25"
  homeyctl energy price formula "min(price * [1.25, 0.125] + [0, 0.86625])"
                                                   # Norway 2026: VAT and strømstøtte
  homeyctl energy price formula --clear            # Remove the formula`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if energyPriceFormulaClear {
			if len(args) > 0 {
				return fmt.Errorf("use either an expression or --clear")
			}
			if err := apiClient.UnsetElectricityPriceUserCosts(); err != nil {
				return err
			}
			color.Green("Removed the electricity price formula\n")
			return nil
		}

		if len(args) == 0 {
			data, err := apiClient.GetElectricityPriceUserCosts()
			if err != nil {
				return err
			}
			if isJSON() {
				outputJSON(data)
				return nil
			}
			formula, err := currentPriceFormula()
			if err != nil {
				return err
			}
			if formula == "" {
				fmt.Println("No formula: Homey uses the spot price as is.")
				return nil
			}
			fmt.Printf("Formula: %s\n", formula)
			priceType, _, err := currentPriceType()
			if err != nil {
				return err
			}
			if priceType != "dynamic" {
				fmt.Printf("Not in use: the price type is %s.\n", priceType)
			}
			return nil
		}

		stored := formulaToHomey(args[0])
		if err := apiClient.SetElectricityPriceUserCosts(stored); err != nil {
			return err
		}
		color.Green("Set electricity price formula: %s\n", formulaFromHomey(stored))
		// The formula is stored; a failed lookup only costs the hint.
		if priceType, _, err := currentPriceType(); err == nil && priceType != "dynamic" {
			fmt.Printf("Not in use until the price type is dynamic (now: %s).\n", priceType)
		}
		return nil
	},
}

var energyPriceSetCmd = &cobra.Command{
	Use:   "set <price>",
	Short: "Set fixed electricity price",
	Long: `Set a fixed electricity price per kWh.

This is the total price Homey uses for cost calculations. You decide what to include:
  - Spot price only (e.g., Nordpool)
  - Spot + grid tariff + taxes
  - Fixed deal price (e.g., "Norgespris" at 0.50 NOK/kWh incl. VAT)

Homey does NOT automatically add grid fees or taxes - set the price you want to use.

Examples:
  homeyctl energy price set 0.50      # Norgespris (0.50 kr/kWh incl. VAT, excl. grid)
  homeyctl energy price set 1.20      # Total price including grid fees
  homeyctl energy price set 0.85      # Spot price estimate`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		var price float64
		if _, err := fmt.Sscanf(args[0], "%f", &price); err != nil {
			return fmt.Errorf("invalid price: %s (use decimal number, e.g., 0.50)", args[0])
		}

		if price < 0 {
			return fmt.Errorf("price cannot be negative")
		}

		if err := apiClient.SetElectricityPriceFixed(price); err != nil {
			return err
		}

		// Also ensure price type is set to fixed
		if err := apiClient.SetElectricityPriceType("fixed"); err != nil {
			return fmt.Errorf("price saved but failed to set price type to fixed: %w", err)
		}

		color.Green("Set fixed electricity price: %.2f NOK/kWh\n", price)
		return nil
	},
}

var energyPriceTypeCmd = &cobra.Command{
	Use:   "type [fixed|dynamic|disabled]",
	Short: "Get or set electricity price type",
	Long: `Get or set the electricity price type.

Types:
  fixed    - Use manually set fixed price (see: homeyctl energy price set)
  dynamic  - Use the zone's spot price, through the formula if one is set
             (see: homeyctl energy price formula)
  disabled - Disable price tracking

Examples:
  homeyctl energy price type           # Show current type
  homeyctl energy price type fixed     # Switch to fixed pricing
  homeyctl energy price type dynamic   # Switch to dynamic pricing`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			priceType, fixed, err := currentPriceType()
			if err != nil {
				return err
			}
			if priceType == "fixed" {
				fmt.Printf("Price type: %s (%.2f NOK/kWh)\n", priceType, fixed)
			} else {
				fmt.Printf("Price type: %s\n", priceType)
			}
			return nil
		}

		// Set type
		priceType := args[0]
		if priceType != "fixed" && priceType != "dynamic" && priceType != "disabled" {
			return fmt.Errorf("invalid price type: %s (use: fixed, dynamic, disabled)", priceType)
		}

		if err := apiClient.SetElectricityPriceType(priceType); err != nil {
			return err
		}

		color.Green("Set electricity price type: %s\n", priceType)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(energyCmd)
	energyCmd.AddCommand(energyLiveCmd)
	energyCmd.AddCommand(energyReportCmd)
	energyCmd.AddCommand(energyPriceCmd)
	energyCmd.AddCommand(energyDeleteCmd)
	energyCmd.AddCommand(energyCurrencyCmd)

	energyReportCmd.AddCommand(energyReportYearCmd)

	energyPriceCmd.AddCommand(energyPriceSetCmd)
	energyPriceCmd.AddCommand(energyPriceTypeCmd)
	energyPriceCmd.AddCommand(energyPriceFormulaCmd)
	energyPriceCmd.Flags().StringVar(&energyPriceDate, "date", "", "Day to show (YYYY-MM-DD, default today)")
	energyPriceFormulaCmd.Flags().BoolVar(&energyPriceFormulaClear, "clear", false, "Remove the formula")

	energyReportCmd.Flags().String("date", "", "Date for report (format: YYYY-MM-DD for day, YYYY-MM for month)")
	energyDeleteCmd.Flags().Bool("force", false, "Confirm deletion")
}
