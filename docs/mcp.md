# Homey flow builder over MCP

`homeyctl mcp` gives MCP clients the flow-building parts of this CLI. It reuses
the CLI in isolated child processes, with fixed argument arrays and no shell.
Homey's credentials remain on the server. The interface does not depend on
Homey's built-in MCP service.

Until a release containing this change is published, build this checkout or use
the prepared Dockerfile. `homeyctl upgrade` installs a published release, which
may not yet include the MCP command; it is not a way to update this development build.

## Available tools

| Tool | Purpose |
| --- | --- |
| `homey_guide` | Embedded workflow and reference guides, including safety and Advanced Flows. |
| `homey_read` | Devices, zones, flows, flow folders, variables and installed apps. |
| `homey_flow_cards` | Installed trigger, condition and action definitions. |
| `homey_flow_autocomplete` | Valid objects for autocomplete card arguments. |
| `homey_flow_find` | Flows referencing a device, variable, flow or ID. |
| `homey_flow_audit` | Structural and reference findings for existing flows. |
| `homey_flow_prepare` | Layout and offline/online validation of a full flow document. |
| `homey_flow_create_draft` | Online-validated, disabled new flow in the AI Flows folder. |
| `homey_flow_update_preview` | Merged before/after preview and an approval hash. |
| `homey_flow_update_apply` | Apply an authorized, current preview; mandatory backup and read-back verification. |

New drafts cannot be enabled through this MCP server. Review and enable them in
Homey. Changes to a flow that will remain active also require `allow_active=true`;
the agent must first explain the effects and obtain user authorization. Approval
hashes bind the current document to the intended update and detect stale previews;
they are not proof of human consent. MCP tool annotations distinguish reads and
writes so clients can provide their own confirmation UI.

There are no arbitrary shell, HomeyScript execution, direct device control,
delete, trigger, or variable-write tools. This first MCP interface focuses on
flow creation and repair. Variable batches and the rest of the CLI remain
available to shell-capable agents under the bundled skill's rules.

Calls are serialized within one server process. Homey provides no transactional
compare-and-swap for these writes; avoid concurrent edits through other server
instances or the Homey UI. Do not retry a timed-out write without inspecting Homey.

## Local Codex and Claude Desktop

Configure Homey credentials for the OS user that will run the server, then use:

```sh
homeyctl mcp
```

This speaks MCP over stdin/stdout. A client normally starts it itself. No listener
or separate MCP secret is required for this local transport.

Example Codex configuration, using the absolute path of the installed binary:

```toml
[mcp_servers.homeyctl]
command = "/absolute/path/to/homeyctl"
args = ["mcp"]
```

Example Claude Desktop local MCP configuration:

```json
{
  "mcpServers": {
    "homeyctl": {
      "command": "/absolute/path/to/homeyctl",
      "args": ["mcp"]
    }
  }
}
```

Merge the entry into the client's existing configuration; do not replace its
other servers. Start a fresh client session after adding it. Local stdio access
works only while the machine hosting the client/server is awake.

## HTTP on an always-on host

Run on a Mac mini, Linux machine or server that can reach the selected Homey.
Generate a separate random MCP secret and store it privately as
`HOMEYCTL_MCP_TOKEN`; do not reuse the Homey API key. For example, generate one
with `openssl rand -hex 32` in the host's private setup terminal.

```sh
homeyctl mcp --transport http --listen 127.0.0.1:8787
```

The endpoint is `/mcp` and uses Streamable HTTP with JSON responses. Every request
requires `Authorization: Bearer <MCP secret>`. Browser-origin requests are rejected.
Use an HTTPS reverse proxy or a suitable private tunnel when reaching it remotely.
Keep the Homey key in the server's own configuration; clients receive only their
MCP credential. Keep the server's configuration/backup directory persistent.

For the prepared Docker Compose service, add `HOMEYCTL_MCP_TOKEN` to your private
`deploy/homey.env`, configure Homey there, then run:

```sh
docker compose -f deploy/compose.yaml --profile mcp up -d --build mcp
```

It restarts after Docker/host restarts and publishes port 8787 only on the host's
loopback address. This does not create a public URL or make the host stay awake.
To stop it while preserving backups:

```sh
docker compose -f deploy/compose.yaml stop mcp
```

Codex can use a reachable HTTP server with a bearer secret supplied privately:

```toml
[mcp_servers.homeyctl]
url = "https://your-verified-mcp-host.example/mcp"
bearer_token_env_var = "HOMEYCTL_MCP_TOKEN"
```

The hostname is a placeholder, not a deployed service. Static bearer tokens grant
access to all tools on this single-Homey server; use a separate server/credential
when an agent should have a different authority boundary.

## ChatGPT and Claude web connectors: remaining deployment work

This build implements stdio and static-bearer HTTP. **It does not implement an
OAuth authorization server or an OAuth gateway.** Do not register it as an
unauthenticated public connector to work around that missing layer.

For normal private ChatGPT/Claude web connector setup, a deployment must add:

1. An always-available host and a reachable HTTPS endpoint (or a supported tunnel
   for the particular client).
2. An OAuth gateway with authorization-code/PKCE support and the required MCP
   authorization/resource metadata. The gateway must authenticate the user and
   replace the upstream Authorization header with this server's private MCP
   secret; it must not expose the unauthenticated backend.
3. Persistent storage for flow backups and Homey credentials.
4. Account linking and an end-to-end test from each selected client.

ChatGPT supports public HTTPS or Secure MCP Tunnel in developer mode, subject to
account/workspace availability. Claude remote connectors originate from
Anthropic's cloud, including when configured in Claude Desktop; a private LAN
address alone is insufficient. Claude Desktop's local stdio configuration above
is a separate connection mechanism.

Nothing in this checkout provisions that gateway, publishes an endpoint, or
links a ChatGPT/Claude account. A bearer token configured for Codex is not evidence
that browser OAuth will work. Choose a host and identity provider before that
deployment step. A Mac mini can run the server/gateway but must stay powered on
and awake. A cloud host needs Homey's verified remote endpoint or a route into
the LAN.

Installing on Homey itself would require a separate Homey SDK app plus a usable
remote authentication path. That packaging and runtime have not been verified;
see [deployment notes](deployment.md#can-it-run-directly-on-homey-pro).

Official references:

- [OpenAI: connecting and testing MCP](https://developers.openai.com/plugins/deploy/connect-chatgpt)
- [OpenAI: MCP OAuth requirements](https://developers.openai.com/plugins/build/auth)
- [Codex MCP configuration](https://learn.chatgpt.com/docs/extend/mcp?surface=cli)
- [Claude remote connectors and network requirements](https://support.claude.com/en/articles/11175166-get-started-with-custom-connectors-using-remote-mcp)
