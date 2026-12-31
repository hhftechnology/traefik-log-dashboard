# Traefik Log Dashboard CLI (Experimental)

A terminal dashboard for Traefik access logs, built with [Bubble Tea](https://github.com/charmbracelet/bubbletea). It reads logs from a Traefik Log Dashboard agent, from a log file, or from built-in demo data.

<img src="../assets/screenshots/cli-dashboard.svg" width="100%" alt="Terminal dashboard showing request, status code and route cards with synthetic data">

Try it without an agent: `traefik-log-dashboard --demo`.

The picture is drawn from the dashboard view with synthetic test data at 120 columns; `scripts/capture.sh` redraws it.

## Installation

### Binary releases

Each release on the [releases page](https://github.com/hhftechnology/traefik-log-dashboard/releases) has a binary for these 11 targets, each with a `.sha256` checksum file:

| OS | Architectures |
|---|---|
| Linux | amd64, arm64, armv7, 386 |
| macOS | amd64, arm64 |
| FreeBSD | amd64, arm64 |
| Windows | amd64, arm64, 386 |

The files are named `traefik-log-dashboard-cli-<version>-<os>-<arch>`, with `.exe` on Windows. Check a download before running it:

```bash
sha256sum -c traefik-log-dashboard-cli-<version>-linux-amd64.sha256
```

### Using Go

```bash
go install github.com/hhftechnology/traefik-log-dashboard/cli/cmd/traefik-log-dashboard@latest
```

### From source

```bash
git clone https://github.com/hhftechnology/traefik-log-dashboard.git
cd traefik-log-dashboard/cli
make build    # writes bin/traefik-log-dashboard
```

## Usage

The CLI has three sources of data, and uses one at a time:

```bash
# A v4 agent (the default source), with a token in a file
traefik-log-dashboard --url http://localhost:5000 --token-file ~/.config/tld/agent-token

# A Traefik access log on this machine; the agent is not contacted
traefik-log-dashboard --file /var/log/traefik/access.log

# Built-in demo data; the agent is not contacted
traefik-log-dashboard --demo
```

### Flags

Flags take one or two dashes (`-url` or `--url`).

| Flag | What it does |
|---|---|
| `--url URL` | Agent URL. Overrides `AGENT_URL`. |
| `--token-file PATH` | File holding the agent token. Overrides `AGENT_TOKEN_FILE`. |
| `--file PATH` | Read the access log from this file instead of the agent. The error log in `ERROR_LOG_PATH` is read too, when that is set. |
| `--demo` | Start with demo data. |
| `--version` | Print the version, the source revision, the agent API version and the Go version, then exit. With `--json`, print them as JSON. `traefik-log-dashboard version` does the same. |
| `-h`, `--help` | Print the flags, then exit. |

There is no flag for the token itself, so it never appears in the process list or in shell history.

### Environment variables

The CLI also reads a `.env` file in the current directory.

| Variable | Default | Meaning |
|---|---|---|
| `AGENT_URL` | `http://localhost:5000` | Agent URL. |
| `AGENT_TOKEN` | none | Agent token. Set this or a token file, not both. |
| `AGENT_TOKEN_FILE` | none | File holding the agent token. |
| `AGENT_PROXY_USER` | none | Basic Auth user of a proxy in front of the agent. Needs `AGENT_PROXY_PASSWORD_FILE`. |
| `AGENT_PROXY_PASSWORD_FILE` | none | File holding that proxy's password. |
| `REFRESH_INTERVAL` | `2s` | How often the agent or file is read. At least `1s`. |
| `REQUEST_TIMEOUT` | `5s`, or three quarters of `REFRESH_INTERVAL` when that is shorter | Limit on each request to the agent. Must be below `REFRESH_INTERVAL`. |
| `MAX_LOGS` | `1000` | Most records kept and shown. |
| `ERROR_LOG_PATH` | none | Traefik error log read with `--file`. |
| `DEMO_MODE` | `false` | Same as `--demo`. |
| `SYSTEM_MONITORING` | `true` | Show the CPU, memory and disk cards (agent mode). |

### Tokens

- The token is sent to the agent in the `X-Agent-Token` header and is never shown on screen or in error messages.
- On Linux, macOS and FreeBSD, a token or password file that its group or other users can read is refused. Run `chmod 600` on it.
- A read-only token is enough for the dashboard. When the token may not read system resources, the CPU, memory and disk cards are hidden.
- When the agent refuses the token, the CLI stops asking and says so. Press `q` and start it again with a new token.

### Version check

Before the dashboard opens, the CLI checks the agent:

- An agent older than v4 has no `/api/v1/health/live` route. The CLI refuses it, because it speaks only the v4 API (API 1.x).
- When the agent's `/api/v1/status` reports an API version, its major number must be 1. When it reports a minimum CLI version, this CLI must be at least that version.
- An agent that doesn't report versions yet is accepted. An agent that can't be reached is checked again on the first refresh.

Demo and file modes skip the check.

### Exit status

| Status | Meaning |
|---|---|
| 0 | Normal exit, including `q` while the dashboard shows an error. |
| 1 | The settings, a token file or a password file can't be used. |
| 2 | The agent refused this CLI: an older agent, another API major version, a minimum CLI version, or a refused token. |

An agent that can't be reached, or an access log that can't be read with `--file`, does not stop the CLI: the dashboard opens, shows the error and tries again on each refresh. Quitting it then is a normal exit, so a script should check the agent's `/api/v1/health/live` instead of this status.

## Views and keys

| Key | Action |
|---|---|
| `1` | Dashboard: total requests, response time, status codes, top routes, backends and services, and CPU, memory and disk |
| `2` | Access logs |
| `3` | Error logs |
| `↑`/`↓` or `k`/`j` | Move through the logs |
| `g`/`G` or `Home`/`End` | First or last record |
| `p` | Next period: all records (the default), last hour, last 24 hours, last 7 days, last 30 days, today, yesterday, this week, this month |
| `r` | Refresh now |
| `d` | Turn demo data on or off |
| `q` or `Ctrl+C` | Quit |

The dashboard needs a terminal of at least 80×24.

## Log formats

With `--file`, the CLI reads the last `MAX_LOGS` lines of the access log. It reads Traefik's JSON format and Common Log Format, and skips other lines.

JSON (recommended):

```json
{
  "ClientAddr": "192.0.2.10:54321",
  "RequestMethod": "GET",
  "RequestPath": "/api/users",
  "DownstreamStatus": 200,
  "Duration": 1234567,
  "RouterName": "api-router",
  "ServiceName": "api-service"
}
```

Common Log Format:

```
192.0.2.10 - - [10/Oct/2025:13:55:36 +0000] "GET /api/users HTTP/1.1" 200 1234
```

## Development

```bash
make build        # bin/traefik-log-dashboard
make test         # unit tests
make build-all    # every release target, with SHA256SUMS, into bin/
make help         # every target
```

`make build-all` builds the 11 release targets with `CGO_ENABLED=0` and `-trimpath`, names them as the release does, and writes a `SHA256SUMS` file. Builds are reproducible: the build time comes from `SOURCE_DATE_EPOCH`, or from the last commit's time when that is not set, so two builds of the same commit are identical. Set `VERSION` to stamp a release number:

```bash
make build-all VERSION=v4.0.0
bash scripts/check-targets.sh   # builds twice; checks 11 binaries, SHA256SUMS and identical hashes
```

`bash scripts/capture.sh` redraws the picture at the top of this file from the dashboard view and the synthetic test fixtures. `TestREADMECapture` fails when the view changes and the picture was not redrawn.

Building needs Go 1.27.5 or later.

## Contributing

Contributions are welcome. Please read the [Contributing Guide](../CONTRIBUTING.md).

## License

GNU Affero General Public License v3.0. See [LICENSE](../LICENSE).

## Related projects

- [Traefik Log Dashboard Agent](../agent): the service the CLI reads from
- [Traefik Log Dashboard](../dashboard): the web dashboard
- [Traefik](https://traefik.io/)
