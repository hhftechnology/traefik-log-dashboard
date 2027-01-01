<div align="center">
  <img src="dashboard/public/favicon.svg" alt="" width="96" />
  <h1>Traefik Log Dashboard</h1>
  <p><b>See who calls your Traefik, what they ask for and what fails, live.<br/>One small agent, one small dashboard, no database server to run.</b></p>
  <p>
    <a href="#easy-setup">Easy setup</a> ·
    <a href="#whats-new-in-v4">What's new in v4</a> ·
    <a href="#small-and-fast">Small and fast</a> ·
    <a href="#a-tour">Tour</a> ·
    <a href="#mobile-app">Mobile app</a> ·
    <a href="https://forum.hhf.technology/c/docs/traefik-log-dashboard-docs">Documentation</a>
  </p>

[![Docker](https://img.shields.io/docker/pulls/hhftechnology/traefik-log-dashboard?style=flat-square)](https://hub.docker.com/r/hhftechnology/traefik-log-dashboard)
[![Docker](https://img.shields.io/docker/pulls/hhftechnology/traefik-log-dashboard-agent?style=flat-square)](https://hub.docker.com/r/hhftechnology/traefik-log-dashboard-agent)
![Stars](https://img.shields.io/github/stars/hhftechnology/traefik-log-dashboard?style=flat-square)
[![Discord](https://img.shields.io/discord/994247717368909884?logo=discord&style=flat-square)](https://discord.gg/HDCt9MjyMJ)
[![Discuss on the HHF forum](https://img.shields.io/badge/discuss-forum.hhf.technology-AD1457?logo=discourse&logoColor=white)](https://forum.hhf.technology/c/traefik-plugins-tools/traefik-log-dashboard)

</div>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/overview.webp">
  <img src="assets/screenshots/light/overview.webp" width="100%" alt="The Overview tab: requests, error rate, latency, bytes sent and active services for the last 24 hours, above the request timeline and the active signals">
</picture>

<p align="center"><sub>Every picture follows your GitHub theme, light or dark. The traffic in them is made up.</sub></p>

<a id="quick-start"></a>

## Easy setup

You need Docker with Compose, and Traefik. These steps are for v4. If you run v3, read [Upgrading from v3](#upgrading-from-v3) first.

**1. Copy and paste this.** It makes a folder, gets the Compose file, and writes a `.env` file with the release to run and a new secret for the agent.

```bash
mkdir -p traefik-log-dashboard/data/logs traefik-log-dashboard/data/positions
cd traefik-log-dashboard
curl -fsSLO https://raw.githubusercontent.com/hhftechnology/traefik-log-dashboard/main/docker-compose.yml
printf 'TLD_IMAGE_TAG=v4.2.0\nTLD_AGENT_TOKEN=%s\n' "$(openssl rand -hex 32)" > .env
```

**2. Have Traefik write an access log.** Mount the `data/logs` folder at `/logs` in Traefik's container, and add this to Traefik's static configuration:

```yaml
accessLog:
  filePath: /logs/access.log
  format: json
```

Does Traefik already write its logs somewhere else? Add `TLD_TRAEFIK_LOGS=/that/folder` to `.env` instead. The file must be named `access.log`. The agent runs as user 65532 and only reads the files, so that user must be able to read them.

**3. Start it, and copy out the one-time setup token.**

```bash
docker compose up -d --wait
docker compose cp traefik-dashboard:/data/v4/dashboard/setup-token ./setup-token
cat setup-token && rm -f setup-token
```

**4. Open http://localhost:3000**, enter the token, and choose a user name and a password of at least 15 characters. That's all: the charts fill as Traefik serves requests.

<p align="center"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/setup.webp">
  <img src="assets/screenshots/light/setup.webp" width="60%" alt="The setup page: setup token, administrator user name and password">
</picture></p>

The [Quick Start Guide](QUICK_START_GUIDE.md) goes on with notifications, alerts, history and backups.

<details>
<summary><b>More options: Traefik's network, PostgreSQL, Kubernetes, every setting</b></summary>

- **Traefik's Docker network**: add [`docker-compose.traefik-network.yml`](docker-compose.traefik-network.yml), so Traefik reaches the dashboard by its service name.
- **PostgreSQL instead of SQLite**: add [`docker-compose.postgres.yml`](docker-compose.postgres.yml). The top of each file shows how.
- **Kubernetes**: see [`k8s/`](k8s) and the Helm chart in [`charts/`](charts/traefik-log-dashboard).
- **Every Compose setting**, such as ports and memory limits: [`compose.env.example`](compose.env.example).

</details>

## What's new in v4

- **A globe of your traffic.** Requests by country on a globe you can turn and zoom, with country flags, in light and dark. The map needs no API key.
- **Every agent counts.** Several Traefik instances in one dashboard, each read all the time, whether or not a browser is open.
- **Up to 30 days at a click.** The server keeps summaries by minute, hour and day, so charts no longer depend on what one browser has loaded, and log rotation doesn't reset them.
- **Click a figure, see its requests.** Error rates, services, routes and status codes open the requests behind them.
- **Sign-in built in.** Accounts with roles, two-step sign-in, OpenID Connect, and API tokens for scripts and the phone app.
- **Alerts from the server.** Thresholds and scheduled reports to Discord, Telegram, Slack, Apprise or any webhook, with a delivery history.
- **Filters you can save.** By address or range, status, response time, service, router, path, user agent or country.
- **No Node server any more.** The dashboard is now one Go program that serves the web app and the API.
- **SQLite or PostgreSQL**, with online backup and restore for SQLite.

The full list is in [CHANGELOG.md](CHANGELOG.md).

## Small and fast

| | Dashboard | Agent |
| --- | --- | --- |
| Image download (amd64) | 10.8 MB | 4.4 MB |
| Peak memory | 28.56 MiB | 7.18 MiB |
| Peak CPU | 12.11% of one core | 10.22% of one core |

The memory and CPU figures come from a load test on a virtual machine: 50,000 real HTTP requests through Traefik, up to 3,105 a second. **Every one of the 50,000 was logged and counted, with no transport errors and no restarts.** 95% of the requests were answered within 75 ms.

<sub>Measured on 2026-12-31 with the published v4 development images of commit <code>62530df</code>, with 16 routers and made-up client addresses from 12 countries. The Traefik proxies in the test had a CPU limit and were the bottleneck, so 3,105 a second is not the dashboard's own limit, which has not been measured. The figures are for the dashboard and the one agent it was counting, and yours depend on your traffic. Image sizes are the compressed downloads of the same images.</sub>

## A tour

### Geography

Where requests come from, on a globe and in a table. Turn the globe, or choose a country to fly to it.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/globe.webp">
  <img src="assets/screenshots/light/globe.webp" width="100%" alt="The globe on the Geography tab, with a circle on each country showing its number of requests">
</picture>

<table>
<tr>
<td width="50%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/map-country.webp">
  <img src="assets/screenshots/light/map-country.webp" width="100%" alt="The map zoomed in on Germany, with the number of requests on each country around it">
</picture></td>
<td width="50%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/countries.webp">
  <img src="assets/screenshots/light/countries.webp" width="100%" alt="Requests by location: a table of countries with flags, requests and share of the total">
</picture></td>
</tr>
<tr><td align="center"><sub>Choose a country to zoom in</sub></td><td align="center"><sub>The same figures as a table</sub></td></tr>
</table>

Pick a country to drill down to its regions and cities, and to see which services and routers its requests reached, over the whole range you chose. Going the other way, pick a service or router on the Traffic tab and choose **Where … is reached from** to list the countries, regions or cities it gets requests from.

This needs a location database file; see [GeoIP](#geoip). Regions and cities need a City database, `DASHBOARD_GEO_CITIES=true` and `DASHBOARD_GEO_BREAKDOWN` left on.

### Traffic and requests

<table>
<tr>
<td width="50%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/traffic.webp">
  <img src="assets/screenshots/light/traffic.webp" width="100%" alt="The Traffic tab: response mix, top services and top routers">
</picture></td>
<td width="50%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/explore.webp">
  <img src="assets/screenshots/light/explore.webp" width="100%" alt="The Explore requests panel: the failed requests of the last hour, narrowed by service">
</picture></td>
</tr>
<tr><td align="center"><sub>Services, routers, routes and hosts</sub></td><td align="center"><sub>Click a figure to see its requests</sub></td></tr>
<tr>
<td width="50%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/logs.webp">
  <img src="assets/screenshots/light/logs.webp" width="100%" alt="The Logs tab: a live table of requests with time, client address, method, path, status, duration and service">
</picture></td>
<td width="50%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/clients.webp">
  <img src="assets/screenshots/light/clients.webp" width="100%" alt="The Clients tab: user agents, and countries with flags">
</picture></td>
</tr>
<tr><td align="center"><sub>The live log</sub></td><td align="center"><sub>Clients</sub></td></tr>
</table>

### Alerts, agents and account

<table>
<tr>
<td width="50%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/alerts.webp">
  <img src="assets/screenshots/light/alerts.webp" width="100%" alt="Alert rules: two thresholds and a daily summary, each with its destination and state">
</picture></td>
<td width="50%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/agents.webp">
  <img src="assets/screenshots/light/agents.webp" width="100%" alt="Agent management: two agents, both online">
</picture></td>
</tr>
<tr><td align="center"><sub>Alert rules</sub></td><td align="center"><sub>Several agents</sub></td></tr>
<tr>
<td width="50%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/account.webp">
  <img src="assets/screenshots/light/account.webp" width="100%" alt="The Account page: two-step sign-in, devices and API tokens">
</picture></td>
<td width="50%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/system.webp">
  <img src="assets/screenshots/light/system.webp" width="100%" alt="The System tab: CPU, memory and disk use of the host">
</picture></td>
</tr>
<tr><td align="center"><sub>Two-step sign-in and API tokens</sub></td><td align="center"><sub>The host</sub></td></tr>
</table>

### In the terminal

The optional [command-line dashboard](cli/README.md) reads an agent or a log file.

<p align="center"><img src="assets/screenshots/cli-dashboard.svg" width="70%" alt="The terminal dashboard with request, status code and route cards"></p>

## Mobile app

The phone app shows the same traffic, with the globe, in light and dark. It signs in directly, through a proxy with Basic Auth, or through Pangolin. Create an API token for it under **Settings → Account**.

<p align="center"><a href="https://play.google.com/store/apps/details?id=com.traefik.logdashboard"><img width="135" height="39" alt="googleplay" src="https://github.com/user-attachments/assets/acbba639-858f-4c74-85c7-92a4096efbf5" /></a></p>

<table>
<tr>
<td width="25%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/mobile/intro-1.webp">
  <img src="assets/screenshots/light/mobile/intro-1.webp" width="100%" alt="Mobile app: First intro page: your Traefik traffic, on your phone">
</picture></td>
<td width="25%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/mobile/intro-2.webp">
  <img src="assets/screenshots/light/mobile/intro-2.webp" width="100%" alt="Mobile app: Second intro page: traffic, clients, geography and system">
</picture></td>
<td width="25%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/mobile/intro-3.webp">
  <img src="assets/screenshots/light/mobile/intro-3.webp" width="100%" alt="Mobile app: Third intro page: the address, token and proxy sign-in to have ready">
</picture></td>
<td width="25%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/mobile/login.webp">
  <img src="assets/screenshots/light/mobile/login.webp" width="100%" alt="Mobile app: Sign-in screen with direct, proxy and Pangolin connections">
</picture></td>
</tr>
<tr><td align="center"><sub>Intro</sub></td><td align="center"><sub>What it shows</sub></td><td align="center"><sub>What you need</sub></td><td align="center"><sub>Sign in</sub></td></tr>
<tr>
<td width="25%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/mobile/dashboard.webp">
  <img src="assets/screenshots/light/mobile/dashboard.webp" width="100%" alt="Mobile app: Dashboard screen with the live request rate, quick stats and services">
</picture></td>
<td width="25%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/mobile/traffic.webp">
  <img src="assets/screenshots/light/mobile/traffic.webp" width="100%" alt="Mobile app: Traffic screen with totals, the request timeline, status codes and latency">
</picture></td>
<td width="25%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/mobile/clients.webp">
  <img src="assets/screenshots/light/mobile/clients.webp" width="100%" alt="Mobile app: Clients screen with the top client addresses">
</picture></td>
<td width="25%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/mobile/more.webp">
  <img src="assets/screenshots/light/mobile/more.webp" width="100%" alt="Mobile app: The More menu with Geography, System, Settings and About">
</picture></td>
</tr>
<tr><td align="center"><sub>Dashboard</sub></td><td align="center"><sub>Traffic</sub></td><td align="center"><sub>Clients</sub></td><td align="center"><sub>More</sub></td></tr>
<tr>
<td width="25%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/mobile/globe.webp">
  <img src="assets/screenshots/light/mobile/globe.webp" width="100%" alt="Mobile app: Geography screen with the globe and requests by country">
</picture></td>
<td width="25%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/mobile/system.webp">
  <img src="assets/screenshots/light/mobile/system.webp" width="100%" alt="Mobile app: System screen with CPU, memory and disk">
</picture></td>
<td width="25%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/mobile/settings.webp">
  <img src="assets/screenshots/light/mobile/settings.webp" width="100%" alt="Mobile app: Settings screen with the connection and the active agent">
</picture></td>
<td width="25%"><picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshots/dark/mobile/about.webp">
  <img src="assets/screenshots/light/mobile/about.webp" width="100%" alt="Mobile app: About screen with the version and links">
</picture></td>
</tr>
<tr><td align="center"><sub>Geography</sub></td><td align="center"><sub>System</sub></td><td align="center"><sub>Settings</sub></td><td align="center"><sub>About</sub></td></tr>
</table>

## How it works

| Component | What it does |
| --- | --- |
| **Agent** | A Go service beside Traefik that reads its logs and serves them to the dashboard. It never changes them. |
| **Dashboard** | A Go server and web app: accounts, stored summaries, charts, map and alerts |
| **CLI** | A terminal dashboard (optional) |

## Keep the logs small

The agent only reads the logs. It never deletes or rotates them, because tools such as CrowdSec may read the same files. Traefik doesn't rotate its access log either, so let [logrotate](https://github.com/logrotate/logrotate) on the host do it. Save this as `/etc/logrotate.d/traefik`, with your own log folder and the name of Traefik's container:

```
/path/to/data/logs/access.log {
    daily
    rotate 7
    missingok
    notifempty
    compress
    delaycompress
    postrotate
        docker kill --signal=USR1 traefik
    endscript
}
```

This keeps seven old files, one a day. The signal makes Traefik open a new `access.log`, and the agent reads the old file to its end before it moves on. Any other tool that reads the log must follow a renamed file too. Try it once with `sudo logrotate --force /etc/logrotate.d/traefik`. If it reports insecure permissions, run `sudo chmod 755` on the log folder.

Leave `traefik.log` out: the signal doesn't affect it. Traefik rotates that file itself with [`log.maxSize`, `log.maxAge` and `log.maxBackups`](https://doc.traefik.io/traefik/reference/install-configuration/observability/logs-and-accesslogs/).

## Upgrading from v3

- **Move the dashboard and every agent together.** A v4 dashboard refuses a v3 agent.
- **Use the v4 `docker-compose.yml`.** The v3 file doesn't work with v4: its health check runs `wget`, which the v4 images don't have, so the dashboard would wait forever for a healthy agent.
- **v4 starts with its own empty state.** Create the administrator, alert rules and notification destinations again. Agents named in the environment (`AGENT_1_URL`, `DASHBOARD_AGENTS_JSON`, `AGENT_API_URL`) are still read.
- **v3's files stay as they are.** v4 never changes them, so you can put v3 back. The Compose file mounts them read-only, only so that v4 can say in its log that they exist.
- **Outside location services are off** until you name them; see [GeoIP](#geoip).

## Settings

`compose.env.example` lists what the Compose files read. These are the settings people change most; the [server](server/README.md#settings) and [agent](agent/README.md) READMEs have the full lists.

### Agent

| Variable | Description | Default |
|----------|-------------|---------|
| `TRAEFIK_LOG_DASHBOARD_ACCESS_PATH` | Access log file or folder; several with commas | `/var/log/traefik/access.log` |
| `TRAEFIK_LOG_DASHBOARD_ERROR_PATH` | Traefik's own log, file or folder | `/var/log/traefik/traefik.log` |
| `TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN` | The secret callers must send | Required |
| `TRAEFIK_LOG_DASHBOARD_SYSTEM_MONITORING` | Report the host's CPU, memory and disks | `true` |
| `TRAEFIK_LOG_DASHBOARD_LISTEN_ADDR` | Address the agent listens on | `:5000` |

### Dashboard

| Variable | Description | Default |
|----------|-------------|---------|
| `DASHBOARD_AGENT_URL`, `DASHBOARD_AGENT_TOKEN` | The agent to read, and its secret | none |
| `AGENT_1_URL`, `AGENT_1_TOKEN`, `AGENT_1_NAME`, `AGENT_2_URL`, ... | Several agents from the environment; more can be added in Settings | none |
| `DASHBOARD_AGENTS_ENV_ONLY` | Allow agents from the environment only | `false` |
| `DASHBOARD_LISTEN_ADDR` | Address the dashboard listens on | `:3000` |
| `DASHBOARD_BASE_PATH` | Serve under a path, such as `/logs` | none |
| `DASHBOARD_REFRESH_INTERVAL_MS` | How often the page refreshes | `5000` |
| `DASHBOARD_MAX_LOGS_DISPLAY` | Log rows a browser keeps | `1000` |
| `DASHBOARD_TRAFFIC_TOP_ITEMS_LIMIT` | Rows in the top lists | `10` |
| `DASHBOARD_SHOW_DEMO_PAGE` | Show the demo page | `true` |
| `DASHBOARD_SKIP_INTRO` | Open the dashboard instead of the landing page | `false` |
| `DASHBOARD_GEOIP_LOCAL_DB_PATH` | Location database file (MMDB) | none |
| `DASHBOARD_GEOIP_PROVIDERS` | Outside location services to ask, in order | none |
| `DASHBOARD_GEO_BREAKDOWN` | Count each country's requests by service and router | `true` |
| `DASHBOARD_GEO_CITIES` | Also count regions and cities; needs `DASHBOARD_GEO_BREAKDOWN` on | `false` |

### GeoIP

Requests by country need a location database in MMDB format, such as MaxMind's free GeoLite2 City or DB-IP's Lite files. Put the file in `./data/geoip` and add this in `docker-compose.override.yml`:

```yaml
services:
  traefik-dashboard:
    volumes:
      - ./data/geoip:/geoip:ro
    environment:
      DASHBOARD_GEOIP_LOCAL_DB_PATH: /geoip/GeoLite2-City.mmdb
```

Then run `docker compose up -d`. The dashboard can also ask an outside service about single addresses the file doesn't know. That sends your visitors' addresses to the service, so it is off unless you name one of `ipwhois`, `internetdata` or `ip2location` in `DASHBOARD_GEOIP_PROVIDERS`. These answers are not used for the counts by country.

With the file set, the dashboard also counts each country's requests by service and router as they arrive (`DASHBOARD_GEO_BREAKDOWN`, on by default). To drill into regions and cities too, use a City database such as GeoLite2-City, keep `DASHBOARD_GEO_BREAKDOWN` on and set `DASHBOARD_GEO_CITIES=true`. Cities are kept by the hour and by the day, as long as the other hourly and daily summaries: 90 and 365 days by default, set by the server's retention settings. Counting starts when a setting is turned on; requests from before are not broken down. City locations are approximate: VPN, mobile and cloud addresses often show the provider's city.

## Roadmap

Planned for v4.3.0: web pages for three things that v4.0.0 has only in its [API](server/README.md). They will be optional, and off until you turn them on in the env file.

- **Users**: add people as a viewer or an admin
- **Audit log**: see who changed what, and when
- **Data retention**: choose how long the dashboard keeps its data

## Documentation

The documentation is on the HHF forum: **[Traefik Log Dashboard Docs](https://forum.hhf.technology/c/docs/traefik-log-dashboard-docs)**. It covers setup, configuration, deployment, notifications and troubleshooting.

These guides are kept in this repository:

- **[Quick Start Guide](QUICK_START_GUIDE.md)**: notifications, alerts, history, backups and troubleshooting
- **[Agent](agent/README.md)**: agent deployment guide
- **[Dashboard](dashboard/README.md)**: web app development
- **[Server](server/README.md)**: every setting and API operation of the dashboard server
- **[CLI](cli/README.md)**: experimental terminal dashboard
- **[Changelog](CHANGELOG.md)**: release history and upgrade notes

## Community & Support

- **Documentation**: [Traefik Log Dashboard Docs](https://forum.hhf.technology/c/docs/traefik-log-dashboard-docs) on the HHF forum
- **Discord**: [Join our community](https://discord.gg/HDCt9MjyMJ)
- **GitHub Issues**: [Report bugs](https://github.com/hhftechnology/traefik-log-dashboard/issues)
- **Docker Hub**: [Agent](https://hub.docker.com/r/hhftechnology/traefik-log-dashboard-agent) | [Dashboard](https://hub.docker.com/r/hhftechnology/traefik-log-dashboard)

## License

This project is licensed under the GNU AFFERO GENERAL PUBLIC LICENSE - see the [LICENSE](LICENSE) file for details.

<div align="center">

**Made with ❤️ for the Traefik community**

⭐ Star this repo if you find it helpful!

[GitHub](https://github.com/hhftechnology/traefik-log-dashboard) | [Discord](https://discord.gg/HDCt9MjyMJ) | [Documentation](https://forum.hhf.technology/c/docs/traefik-log-dashboard-docs) | [Changelog](CHANGELOG.md)

</div>
