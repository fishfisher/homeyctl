package mcpserver

import (
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// HTTPHandler is an authenticated Streamable HTTP endpoint. The bearer secret
// is for this MCP server, not Homey's API key. Browser connectors requiring OAuth
// need an OAuth gateway; static bearer authentication does not supply that flow.
func HTTPHandler(server *mcp.Server, token string) (http.Handler, error) {
	if len(token) < 32 || strings.TrimSpace(token) != token {
		return nil, fmt.Errorf("HOMEYCTL_MCP_TOKEN must be a separate random secret of at least 32 characters")
	}
	expected := sha256.Sum256([]byte(token))
	transport := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mcp" {
			http.NotFound(w, r)
			return
		}
		// Clients connect from their backend; browser-origin calls are unnecessary.
		if r.Header.Get("Origin") != "" {
			http.Error(w, "browser origin not allowed", http.StatusForbidden)
			return
		}
		fields := strings.Fields(r.Header.Get("Authorization"))
		if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		actual := sha256.Sum256([]byte(fields[1]))
		if subtle.ConstantTimeCompare(actual[:], expected[:]) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "invalid token", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		transport.ServeHTTP(w, r)
	}), nil
}
