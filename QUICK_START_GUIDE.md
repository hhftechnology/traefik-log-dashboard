# Quick Start Guide

What to do once the dashboard runs and you have signed in as its first administrator. The [README](README.md#quick-start) covers the installation.

## 1. Add a notification destination

Open **Settings → Alerts → Destinations** and add one. Each destination has a test button that sends a message right away.

| Type | What you need |
| --- | --- |
| Discord | A webhook URL: channel settings → **Integrations** → **Webhooks** → **New Webhook** |
| Telegram | A bot token from [@BotFather](https://t.me/botfather), and the ID of the chat the bot was added to |
| Slack | An incoming-webhook URL |
| Apprise | The address of your Apprise API and the key of a configuration saved in it |
| Webhook | Any address that accepts a JSON `POST` |

Addresses and tokens can be written but never read back. An address on a private network is refused unless the dashboard runs with `ALERT_ALLOW_PRIVATE_WEBHOOKS=true`.

## 2. Add an alert rule

Open **Settings → Alerts → Rules** and choose **Add a rule**. The server checks rules itself, so no browser has to stay open.

| Trigger | When it sends |
| --- | --- |
| Threshold | Once when a value crosses its limit, and again only after it has been back to normal |
| Interval | A report at a fixed interval |
| Daily summary | A report once a day at the time you choose, in UTC |

Thresholds can watch the error rate, response time, request count, request rate, and the shares of log lines that could not be read. Reports can also list the top routes, services, routers, hosts, status codes, user agents and countries. Client addresses are not kept in the summaries, so a report can't list them.

**History** in the same place shows each alert and whether every destination received it.

## 3. Choose how long history is kept

The dashboard stores summaries, not requests: by default minutes for 7 days, hours for 90 days and days for 365 days. Set `DASHBOARD_RETENTION_MINUTE`, `DASHBOARD_RETENTION_HOUR` and `DASHBOARD_RETENTION_DAY` to change that.

To also keep single requests for up to 7 days, set `DASHBOARD_ARCHIVE_ENABLED=true`. This is off by default. The [server README](server/README.md#raw-archive) lists what is stored and who can read it.

## 4. Use the API

Create a token under **Settings → Account**, with only the permissions the script needs, and send it with each request:

```bash
curl -H "Authorization: Bearer $TOKEN" http://localhost:3000/api/v1/agents
```

Behind a proxy with Basic Auth, send it in `X-TLD-Token` instead. The API is described in [`api/openapi.yaml`](api/openapi.yaml). The v3 routes, such as `/api/alerts`, `/api/webhooks` and `/api/historical`, are gone.

## 5. Back up

With SQLite, while the dashboard runs:

```bash
sudo install -d -o 65532 -g 65532 -m 700 backups
docker compose run --rm --no-deps -v ./backups:/backups traefik-dashboard \
  backup --out /backups/state-$(date +%Y%m%d).db
```

The top of [`docker-compose.yml`](docker-compose.yml) shows how to restore, and [`docker-compose.postgres.yml`](docker-compose.postgres.yml) covers PostgreSQL.

## 6. When something doesn't work

| What you see | What to check |
| --- | --- |
| No setup token | It is deleted once setup is done. Until then, `docker compose logs traefik-dashboard` names the file |
| A service is not healthy | `docker compose logs traefik-agent traefik-dashboard`; a bad setting is named in one line |
| The agent is offline or unauthorized | **Settings → Agents → Health** gives the reason. Both services must have the same `TLD_AGENT_TOKEN` |
| No requests appear | Traefik writes to the folder in `TLD_TRAEFIK_LOGS`, and user 65532 can read the files |
| "Country counts are turned off" | Set up a location database; see [GeoIP](README.md#geoip) |
| A forgotten password | `docker compose exec traefik-dashboard /usr/local/bin/dashboard admin reset-password --user NAME` prints a new one |
