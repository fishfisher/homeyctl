# Running homeyctl for agents

An agent runs `homeyctl` where the agent has a shell. The CLI sends requests to
Homey's API and exits. Homey stores the flows and executes their triggers and
actions independently of the agent. Keeping an idle CLI container running does
not make it available to remote agents; run `homeyctl mcp` for that interface.
See [MCP setup](mcp.md) for supported tools and authentication requirements.

| Agent location | Deployment |
| --- | --- |
| Computer or server on the home network | Install the CLI and skill there; use the local Homey HTTPS address. |
| Cloud agent with a shell and outbound networking | Install the Linux CLI and skill in its environment; use a verified Homey remote HTTPS endpoint or a VPN. Preserve backups between tasks. |
| Agent that can only call MCP/HTTP tools | Run `homeyctl mcp` on an available host. Web connectors also need reachable HTTPS and compatible OAuth authentication. |
| Mac mini kept running | Can host a shell-capable agent and this macOS CLI. It must remain powered on, awake, and connected. |

Turning off the computer running an agent also stops that agent. Installing the
CLI on Homey would not move the agent there.

## Linux binaries

Published releases containing Linux support include `homeyctl-linux-amd64` and
`homeyctl-linux-arm64`, with SHA-256 checksums. Older macOS-only releases cannot
be installed on Linux. Until a new release is published, build this checkout
with Go 1.25 or newer:

```sh
make build-linux
```

Copy the matching file from `dist/` to the agent machine as `homeyctl` on its PATH.
The arm64 binary requires a 64-bit OS; it is not for 32-bit Raspberry Pi OS.
For a native build on either macOS or Linux:

```sh
go build -o homeyctl .
./homeyctl --version
```

Once Linux assets are published, `sh ./install.sh` selects the OS/architecture,
verifies the downloaded binary, and installs it to `~/.local/bin`. Put that
directory on the agent's PATH. Use `homeyctl upgrade` for later releases.

## Configure the agent's connection

Create a dedicated API key in **my.homey.app → Settings → API Keys**. Inject it
through the agent host's secret settings, or keep local configuration private.
Do not put it in prompts, source control, Docker images, or flow JSON.

For an agent on the same LAN/VPN:

```text
HOMEY_MODE=local
HOMEY_LOCAL_ADDRESS=https://192-168-1-50.homey.homeylocal.com
HOMEY_LOCAL_TOKEN=<key from the host's secret store>
HOMEYCTL_NO_UPDATE_CHECK=1
```

Replace the sample address with the selected Homey's address. Fixed DHCP leases
make a local address more predictable. A cloud machine cannot reach a private
192.168.x.x address without a route into that network.

For an agent using Homey's remote endpoint:

```text
HOMEY_MODE=cloud
HOMEY_CLOUD_ADDRESS=<the selected Homey's verified remote HTTPS URL>
HOMEY_CLOUD_TOKEN=<a key accepted by that Homey>
HOMEYCTL_NO_UPDATE_CHECK=1
```

Obtain `remoteUrl` for the selected Homey from Athom account discovery or Homey's
developer tools. Do not guess the hostname from its local IP address, and do not
use `api.athom.com` as the device API URL. Addresses can change; test the actual
endpoint and key from the agent's environment. This uses Homey's Web API, not
the built-in Homey MCP. No router port forwarding is needed for a working Homey
remote endpoint. `auto` mode selects a configured address; it does not retry a
failed local request through the cloud.

For flow editing, select `homey.flow`, `homey.device.readonly`,
`homey.zone.readonly`, and `homey.logic.readonly`. Add `homey.logic` if the agent
will create or edit Logic variables. Additional tasks can require additional
scopes; for example, `snapshot` needs `homey.system.readonly` and installed app
discovery needs `homey.app.readonly`. `homey.flow` also grants flow execution:
the API key is not a draft-only permission boundary.

Verify access without changing Homey:

```sh
homeyctl auth status
homeyctl devices list --json
homeyctl zones list --json
homeyctl flows list --json
homeyctl variables list --json
homeyctl flows cards --type action --json
```

A 403 for one command does not mean the endpoint is unreachable. Check which
scope that operation requires. Do not silently grant full owner access.

## Install the agent instructions

Install the bundled skill in the directory your agent actually loads:

```sh
homeyctl install-skill --path ~/.agents/skills
# For agents that load Codex's personal skills directory:
homeyctl install-skill --path ~/.codex/skills
```

Choose the applicable command, then start/reload the agent according to its host.
Install the skill inside the remote agent environment, not just on your laptop.
The skill describes discovery, graph layout, validation, disabled AI drafts,
mandatory backups, and approval before activation. It does not itself provide
tools to an MCP-only client.

Keep flow drafts and the configuration directory on persistent storage. Linux
uses `$XDG_CONFIG_HOME/homeyctl` or `~/.config/homeyctl`; macOS uses
`~/Library/Application Support/homeyctl`. Existing-flow edits and deletions fail
if the CLI cannot save a backup. Ephemeral cloud task directories can disappear
after a run, so export backups to durable storage before the task ends. Avoid
simultaneous edits to the same flow by multiple agents.

## Docker on a Linux server or NAS

The image runs as an unprivileged user, includes HTTPS certificates, and keeps
configuration and backups under `/data/homeyctl`. Its default service runs CLI
commands. The optional `mcp` profile runs an authenticated HTTP tool server.
For direct CLI use, the agent must be able to invoke the container and pass its
draft files to it.

From the repository root:

```sh
cp deploy/homey.env.example deploy/homey.env
chmod 600 deploy/homey.env
# Edit deploy/homey.env with your Homey's address and API key.
docker compose -f deploy/compose.yaml build
docker compose -f deploy/compose.yaml run --rm homeyctl devices list --json
docker compose -f deploy/compose.yaml run --rm homeyctl flows list --json
```

The named volume `homeyctl-data` persists backups across runs. Docker may prefix
its name with the Compose project name. Do not use `down --volumes` if you need
those backups. `deploy/homey.env` is ignored by Git and excluded from image builds.
Docker administrators can inspect container environment variables; protect the
host accordingly.

For a draft in a local folder:

```sh
docker compose -f deploy/compose.yaml run --rm \
  -v "$PWD/drafts:/work:ro" homeyctl \
  flows create /work/draft.json --ai --dry-run
```

This only previews the draft. Validate it locally and online, then follow the
skill's review workflow before creation or activation. A read-only draft mount
cannot be used for `flows layout --write`; lay out the file on the agent host
or mount a writable folder owned by the container's UID 65532.

The default CLI service starts no listener and publishes no ports. Use a known Homey address;
mDNS discovery is generally unavailable through Docker's default bridge network.
Use API keys instead of interactive browser login on headless hosts. Rebuild the
image to update it; in-place `homeyctl upgrade` cannot replace its read-only
executable.

For cross-platform images, use Docker Buildx and the matching target, for example
`docker buildx build --platform linux/amd64 --load -t homeyctl:local .`.

## Can it run directly on Homey Pro?

Homey's supported app runtimes are Node.js and Python, installed as Homey SDK
apps with a manifest. This Go CLI is not such an app and cannot be installed
with `homey app install` as it stands. A Linux build alone does not supply the
Homey app lifecycle, permissions, persistent storage, or a remotely callable
agent tool interface.

A custom Homey app could implement an authenticated API/tool adapter. That is
a separate integration project: it would need to retain the CLI's validation,
backup, draft, and approval behavior and provide a connection usable by the
chosen agent. Bundling a native executable would also need validation on the
actual Homey model and app sandbox; it is not established by these Linux builds.

For shell-capable agents, first use the CLI on the agent's own host with Homey's
existing Web API. This avoids needing a separate bridge on Homey.

References:

- [Homey API keys and local HTTPS](https://support.homey.app/hc/en-us/articles/8178797067292-Create-and-use-API-Keys-on-Homey-Pro)
- [Homey local and remote URL discovery](https://api.developer.homey.app/http-and-socket.io/http-specification)
- [Homey app runtimes and manifests](https://apps.developer.homey.app/the-basics/app/manifest)
- [Homey CLI app installation](https://apps.developer.homey.app/the-basics/getting-started/homey-cli)
