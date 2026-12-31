<div align="center">
    <h1>Traefik Log Dashboard</h1>
    <p>Comprehensive real-time analytics platform for Traefik reverse proxy logs</p>

[![Docker](https://img.shields.io/docker/pulls/hhftechnology/traefik-log-dashboard?style=flat-square)](https://hub.docker.com/r/hhftechnology/traefik-log-dashboard)
[![Docker](https://img.shields.io/docker/pulls/hhftechnology/traefik-log-dashboard-agent?style=flat-square)](https://hub.docker.com/r/hhftechnology/traefik-log-dashboard-agent)
![Stars](https://img.shields.io/github/stars/hhftechnology/traefik-log-dashboard?style=flat-square)
[![Discord](https://img.shields.io/discord/994247717368909884?logo=discord&style=flat-square)](https://discord.gg/HDCt9MjyMJ)
[![Discuss on the HHF forum](https://img.shields.io/badge/discuss-forum.hhf.technology-AD1457?logo=discourse&logoColor=white)](https://forum.hhf.technology/c/traefik-plugins-tools/traefik-log-dashboard)
</div>

## Components

| Component | Description |
|-----------|-------------|
| **Agent** | Go service that reads Traefik's logs and serves them to the dashboard |
| **Dashboard** | Go server and web app: accounts, stored summaries, charts, map and alerts |
| **CLI** | Terminal dashboard using Bubble Tea (optional) |

---
### Traefik Dashboard mobile app.

<div align="center">
<a href="https://apps.apple.com/us/app/#"><img width="135" height="39" alt="appstore" src="https://github.com/user-attachments/assets/45e31a11-cf6b-40a2-a083-6dc8d1f01291" /></a>&nbsp;&nbsp;&nbsp;&nbsp;&nbsp;<a href="https://play.google.com/store/apps/details?id=com.traefik.logdashboard"><img width="135" height="39" alt="googleplay" src="https://github.com/user-attachments/assets/acbba639-858f-4c74-85c7-92a4096efbf5" /></a>
</div>

### All apps are Pangolin and Basis auth supported.
---
<img width="1920" height="1440" alt="dashboard" src="https://github.com/user-attachments/assets/711a026b-c779-4b56-8be6-8471b9a7c144" />
<img width="1920" height="1440" alt="client_dashboard" src="https://github.com/user-attachments/assets/8b3e9c85-00bb-473d-a0d8-695829b8e7d0" />
<img width="1920" height="1440" alt="traffic_dashboard" src="https://github.com/user-attachments/assets/0077490c-4677-4c5a-87d2-d1ea25c42899" />
<img width="1920" height="1440" alt="system_dashboard" src="https://github.com/user-attachments/assets/d769d9be-5232-4360-9d40-605ead33a7e4" />
<img width="1920" height="1440" alt="overview_dashboard" src="https://github.com/user-attachments/assets/e9abfc8b-cea3-4913-86db-e8efdd8879e8" />
<img width="1920" height="1440" alt="maps_dashboard" src="https://github.com/user-attachments/assets/1ddfa5fd-eb15-43fd-a36a-39341d8c22ae" />
<img width="1920" height="1440" alt="logs_dashboard" src="https://github.com/user-attachments/assets/ad535e44-d0f7-491e-be2f-de0a409597f6" />
<img width="1920" height="1440" alt="filter_dashboard" src="https://github.com/user-attachments/assets/8412d9ce-e7df-404a-be66-d8639be0115d" />

## Quick Start

You need Docker with Compose, and Traefik writing an access log. These steps are for v4. If you run v3, read [Upgrading from v3](#upgrading-from-v3) first.

### 1. Get the Compose files

```bash
mkdir -p traefik-log-dashboard/data/logs traefik-log-dashboard/data/positions
cd traefik-log-dashboard
base=https://raw.githubusercontent.com/hhftechnology/traefik-log-dashboard/main
curl -fsSLO "$base/docker-compose.yml"
curl -fsSL "$base/compose.env.example" -o .env
```

### 2. Fill in `.env`

Set the two required values. Everything else in the file is optional.

- `TLD_IMAGE_TAG`: the release to run, such as `4.0.0`
- `TLD_AGENT_TOKEN`: the secret the dashboard sends to the agent; make one with `openssl rand -hex 32`

If Traefik writes its logs somewhere else than `./data/logs`, set `TLD_TRAEFIK_LOGS` to that folder.

### 3. Have Traefik write an access log

In Traefik's static configuration, with the same folder mounted at `/logs`:

```yaml
accessLog:
  filePath: /logs/access.log
  format: json
```

The agent runs as user 65532 and only reads the files, so that user must be able to read them.

### 4. Start

```bash
docker compose up -d
docker compose ps    # both services report (healthy)
```

To let Traefik reach the dashboard by its service name, add [`docker-compose.traefik-network.yml`](docker-compose.traefik-network.yml). For PostgreSQL instead of SQLite, add [`docker-compose.postgres.yml`](docker-compose.postgres.yml). The top of each file shows how.

### 5. Create the first administrator

The dashboard writes a one-time setup token to its state volume. Copy it out:

```bash
docker compose cp traefik-dashboard:/data/v4/dashboard/setup-token ./setup-token
cat setup-token && rm -f setup-token
```

Open http://localhost:3000, enter the token and choose a user name and a password of at least 15 characters.

The [Quick Start Guide](QUICK_START_GUIDE.md) goes on with notifications, alerts, history and backups. For Kubernetes, see [`k8s/`](k8s) and the Helm chart in [`charts/`](charts/traefik-log-dashboard).

---

## Upgrading from v3

- **Move the dashboard and every agent together.** A v4 dashboard refuses a v3 agent.
- **Use the v4 `docker-compose.yml`.** The v3 file doesn't work with v4: its health check runs `wget`, which the v4 images don't have, so the dashboard would wait forever for a healthy agent.
- **v4 starts with its own empty state.** Create the administrator, alert rules and notification destinations again. Agents named in the environment (`AGENT_1_URL`, `DASHBOARD_AGENTS_JSON`, `AGENT_API_URL`) are still read.
- **v3's files stay as they are.** v4 never changes them, so you can put v3 back. The Compose file mounts them read-only, only so that v4 can say in its log that they exist.
- **Outside location services are off** until you name them; see [GeoIP](#geoip).

---

## Key Features

- **Multi-agent**: several Traefik instances in one dashboard
- **Accounts**: roles, two-step sign-in, OpenID Connect and API tokens
- **Stored summaries**: totals and charts for up to 30 days at a click, whether or not a browser is open
- **Drill-down**: open any figure to see the requests behind it
- **Geography**: requests by country, on a map that needs no API key
- **Alerts**: thresholds and scheduled reports to Discord, Telegram, Slack, Apprise or any webhook
- **Terminal dashboard**: a CLI with Bubble Tea (optional)

---

## Environment Variables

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

---

## Documentation

The documentation is on the HHF forum: **[Traefik Log Dashboard Docs](https://forum.hhf.technology/c/docs/traefik-log-dashboard-docs)**. It covers setup, configuration, deployment, notifications and troubleshooting.

These guides are kept in this repository:

- **[Quick Start Guide](QUICK_START_GUIDE.md)**: notifications, alerts, history, backups and troubleshooting
- **[Agent](agent/README.md)**: agent deployment guide
- **[Dashboard](dashboard/README.md)**: web app development
- **[Server](server/README.md)**: every setting and API operation of the dashboard server
- **[CLI](cli/README.md)**: experimental terminal dashboard
- **[Changelog](CHANGELOG.md)**: release history and upgrade notes

---

## Community & Support

- **Documentation**: [Traefik Log Dashboard Docs](https://forum.hhf.technology/c/docs/traefik-log-dashboard-docs) on the HHF forum
- **Discord**: [Join our community](https://discord.gg/HDCt9MjyMJ)
- **GitHub Issues**: [Report bugs](https://github.com/hhftechnology/traefik-log-dashboard/issues)
- **Docker Hub**: [Agent](https://hub.docker.com/r/hhftechnology/traefik-log-dashboard-agent) | [Dashboard](https://hub.docker.com/r/hhftechnology/traefik-log-dashboard)

---

## License

This project is licensed under the GNU AFFERO GENERAL PUBLIC LICENSE - see the [LICENSE](LICENSE) file for details.

---

<div align="center">

**Made with ❤️ for the Traefik community**

⭐ Star this repo if you find it helpful!

[GitHub](https://github.com/hhftechnology/traefik-log-dashboard) | [Discord](https://discord.gg/HDCt9MjyMJ) | [Documentation](https://forum.hhf.technology/c/docs/traefik-log-dashboard-docs) | [Changelog](CHANGELOG.md)

</div>
