package cmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/fishfisher/homeyctl/internal/mcpserver"
)

var mcpCmd = &cobra.Command{
	Use:   "mcp",
	Short: "Serve flow-building tools over MCP (stdio or authenticated HTTP)",
	Long: `Expose discovery, layout, validation, disabled flow creation, and reviewed
flow updates to MCP clients. The CLI's mandatory backups and read-back checks
are reused. No arbitrary commands, flow activation, or device control are exposed.

Default transport is stdio for local clients. HTTP requires a separate random
HOMEYCTL_MCP_TOKEN (at least 32 characters) and listens on loopback by default.
Use HTTPS when forwarding HTTP beyond the host. ChatGPT/Claude web connectors
need a compatible OAuth gateway; this command does not implement OAuth login.

Examples:
  homeyctl mcp
  homeyctl mcp --transport http --listen 127.0.0.1:8787`,
	Args: cobra.NoArgs,
	// The server never writes non-protocol text to stdout. Each child command
	// performs its own configuration validation, without background update checks.
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error { return nil },
	RunE: func(cmd *cobra.Command, args []string) error {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		guides := make(map[string]string)
		if skillFS != nil {
			for _, topic := range []string{"workflow", "safety", "advanced-flows", "logic-and-variables", "command-reference"} {
				path := skillDirName + "/references/" + topic + ".md"
				if topic == "workflow" {
					path = skillDirName + "/SKILL.md"
				}
				guide, err := fs.ReadFile(skillFS, path)
				if err != nil {
					return err
				}
				guides[topic] = string(guide)
			}
		}
		server := mcpserver.New(versionInfo.Version, mcpserver.ProcessRunner(exe), guides)
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		transport, _ := cmd.Flags().GetString("transport")
		switch transport {
		case "stdio":
			return server.Run(ctx, &mcp.StdioTransport{})
		case "http":
			handler, err := mcpserver.HTTPHandler(server, os.Getenv("HOMEYCTL_MCP_TOKEN"))
			if err != nil {
				return err
			}
			listen, _ := cmd.Flags().GetString("listen")
			httpServer := &http.Server{Addr: listen, Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 3 * time.Minute, IdleTimeout: 60 * time.Second}
			go func() {
				<-ctx.Done()
				shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = httpServer.Shutdown(shutdown)
			}()
			fmt.Fprintf(cmd.ErrOrStderr(), "homeyctl MCP listening on %s/mcp\n", listen)
			if err := httpServer.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		default:
			return fmt.Errorf("transport must be stdio or http")
		}
	},
}

func init() {
	mcpCmd.Flags().String("transport", "stdio", "MCP transport: stdio or http")
	mcpCmd.Flags().String("listen", "127.0.0.1:8787", "HTTP listen address")
	rootCmd.AddCommand(mcpCmd)
}
