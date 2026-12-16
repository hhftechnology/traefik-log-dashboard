# Changelog

All notable changes to Traefik Log Dashboard are recorded in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses [Semantic Versioning](https://semver.org/). Work merged into `dev-dashboard` is listed under **Unreleased** until it ships in a tagged release.

## [Unreleased]

### Removed

- **Documentation site (`docs/`)**: Removed the Fumadocs/Next.js documentation site from the repository. The project no longer builds or maintains a separate docs site. This removes the `docs/` app (pages, MDX content, search API, Open Graph images, sitemap and robots routes) and its separate `package.json` and `package-lock.json`, which also drops the Next.js and Fumadocs dependency tree that only the docs site used.
- **v1 to v2 migration guide (`docs/MigrationV1toV2.md`)**: Removed with the docs folder. The guide is still available in the `v3.1.1` tag and earlier release tags.

### Changed

- **Changelog location**: The release history that lived in `docs/content/docs/changelog.mdx` now lives in this `CHANGELOG.md` at the repository root, converted from MDX to plain Markdown. Entries below this section are carried over unchanged apart from that conversion; releases v2.5.0 to v3.1.1 were not recorded in the old docs changelog.
- **Release notes**: The changelog link in the GitHub release body written by `.github/workflows/build-and-publish.yml` now points to `CHANGELOG.md` in the repository at the released tag, instead of the docs site's changelog page.
- **README**: The Documentation section now points to the guides kept in the repository (the main README, `QUICK_START_GUIDE.md`, the agent, dashboard and CLI READMEs and this changelog). The documentation site links and the `cd docs && npm install && npm run dev` instructions were removed.

### Notes

- No application code, container image, Helm chart, Kubernetes manifest or CI build path depended on `docs/`, so the agent, dashboard and CLI builds are unaffected. The CI workflow never built or deployed the docs site.
- If the site at `traefik-log-dashboard.hhf.technology` is hosted outside this repository (for example a Pages project that builds from `docs/`), that deployment needs to be switched off or redirected separately.

---

## v2.4.1 (2026-01)

### Bug Fixes

- **Dark Mode**: Fixed various dark mode styling issues across components
- **UI Polish**: Various bug fixes for cards, charts, and dashboard layout
- **Issue**
- Fix #166: SHOW_DEMO_PAGE env var - sidebar now respects NEXT_PUBLIC_SHOW_DEMO_PAGE=false
- Fix #165: Health check rate limiting - only check selected agent status on mount, not all agents
- Fix #163: Rate limit too restrictive - increased limit to 500/min and exclude internal API routes
- Fix #159: MAX_LOGS_DISPLAY not working - use NEXT_PUBLIC_MAX_LOGS_DISPLAY env var for log limits
- Disable auto-refresh in agent health dashboard by default to prevent excessive API requests

### Improvements

- Enhanced map transitions between globe and flat map views
- Improved responsive design for dashboard components

---

## v2.4.0 (2026-01)

### Bug Fixes

- **Dark Mode**: Fixed various dark mode styling issues across components
- **Sidebar**: Improved navigation and renamed menu items for clarity
- **Interactive Map**: Fixed D3.js map rendering and geolocation display issues
- **UI Polish**: Various bug fixes for cards, charts, and dashboard layout

### Improvements

- Enhanced map transitions between globe and flat map views
- Improved responsive design for dashboard components
- Better error handling in geolocation lookups

---

## v2.3.0 (2025-12-30)

### Architecture Changes

- **GeoIP moved to Dashboard**: Geographic IP lookup now handled entirely by the dashboard using `geolite2-redist` npm package. No configuration required - databases are auto-downloaded.
- **Agent simplified**: Removed GeoIP configuration from agent. Agent now focuses solely on log parsing and system monitoring.

### Performance Improvements

- **Dashboard rendering**: Added React.memo to card components (StatCard, TopRoutesCard, BackendsCard, TimelineCard, StatusCodeDistributionCard, TopServicesCard, RoutersCard)
- **Dynamic imports**: Heavy components (TimelineCard, StatusCodeDistributionCard, UserAgentsCard, RecentLogsTable, InteractiveGeoMap) now lazy-loaded with skeleton states
- **Bundle size reduced**: Dashboard First Load JS reduced from 301 kB to 168 kB (44% reduction)
- **Agent log parsing**: Fixed O(n^2) tail operation, replaced with O(n) reverse-then-flip approach
- **Agent sorting**: Replaced bubble sort with sort.Strings (O(n log n))
- **Agent memory**: Added slice pre-allocation throughout log parsing code
- **Metrics deduplication**: Fixed timestamp causing redundant API calls

### Documentation

- Updated all documentation to reflect GeoIP architecture change
- Removed outdated GeoIP configuration from agent docs
- Simplified quickstart guide
- Cleaned up redundant files (REFACTORING_*.md, docs/archive/*)

### Breaking Changes

- Agent no longer supports GeoIP environment variables (`TRAEFIK_LOG_DASHBOARD_GEOIP_*`)
- GeoIP volume mount no longer needed on agent containers

---

## v2.3.0 (2025-12-14)

> **Major Release:** This release includes critical security patches and significant feature improvements.

### Security

- CVE-2025-55182 Fix: Updated to Next.js 15.1.9

### Features

- Interactive Globe: 3D globe visualization with smooth transitions to geographic maps
- Globe-to-Map Transform: Seamless animated transitions between 3D and 2D views
- Enhanced Agent Health: Real-time status tracking with visual health indicators
- Background Schedulers: Server-side alert processing via Next.js instrumentation
- Advanced Filtering: Include/exclude modes for precise log filtering
- Geographic Filtering: Filter by country and city fields
- Custom Filter Editing: Edit existing filters without recreating them
- Exclude Unknown: Option to hide logs with "Unknown" router/service

### Improvements

- Log Parsing: Optimized parser with better error handling
- Memory Management: Reduced memory usage in agent and dashboard
- GeoIP Lookups: Faster geolocation with improved caching
- Agent Context: Better state management and parallel fetching
- Private IP Handling: Special treatment for 11.x.x.x and other private ranges

### Bug Fixes

- Fixed Discord notifications not sending when dashboard is closed
- Fixed IP filter behavior (include mode now works correctly)
- Fixed GeoIP incorrectly identifying 11.0.0.0/8 as US
- Fixed agent health status stuck on "checking"
- Fixed date handling in alert stats
- Fixed location API status endpoint

### Technical Changes

- Updated to Next.js 15.1.9
- Updated React to 19.2.0
- Improved middleware architecture
- Added global error handling
- Enhanced instrumentation

---

## v2.2.3 (2025-12-12)

### Security

- CVE-2025-55182 security patches
- Updated dependencies

---

## v2.2.2 (2025-12-11)

### Features

- Discord alert bug fixes
- UI improvements for agent management

---

## v2.2.1 (2025-12-10)

### Bug Fixes

- Fixed alert processing issues
- UI refinements

---

## v2.2.0 (2025-12)

### Features

- Daily Summary Alerts: Scheduled daily reports
- Alert Statistics: View alert trigger history
- Test Notifications: Verify webhook configuration
- Historical Data: Long-term metrics storage

### Improvements

- Better alert engine performance
- Improved notification delivery

---

## v2.1.0 (2024)

### Features

- Alert System: Threshold-based alerting
- Discord Webhooks: Native Discord integration
- Custom Notifications: Generic webhook support
- Filter Improvements: Better UI for filter management

---

## v2.0.0 (2024)

> **Breaking Changes:** Major architectural changes. See the v1 to v2 migration guide under Upgrade Notes.

### Features

- Multi-Agent Architecture: Manage multiple Traefik instances
- SQLite Database: Persistent agent configuration
- Environment Protection: Prevent deletion of docker-compose agents
- Agent Import/Export: Backup and restore configurations
- Bulk Operations: Manage multiple agents simultaneously
- Enhanced Error Handling: Better error messages
- Performance Improvements: Parallel fetching and optimized state

### Breaking Changes

- Changed from single agent to multi-agent architecture
- Environment variables restructured
- Database schema changes
- API endpoint modifications

---

## v1.x (2023-2024)

### Features

- Initial release with single agent support
- Real-time log monitoring
- Basic filtering and analytics
- GeoIP integration
- CLI dashboard
- Docker support

---

## Upgrade Notes

### Upgrading to v2.4.1

No breaking changes. Simply pull the latest images:

```bash
docker compose pull
docker compose up -d
```

### Upgrading to v2.4.0

1. Remove GeoIP volumes and environment variables from agent containers
2. Pull latest images:

```bash
docker compose pull
docker compose up -d
```

GeoIP will work automatically in the dashboard without any configuration.

### Upgrading to v2.3.0

No breaking changes. Simply pull the latest images:

```bash
docker compose pull
docker compose up -d
```

### Upgrading from v1.x to v2.x

See the [v1 to v2 migration guide](https://github.com/hhftechnology/traefik-log-dashboard/blob/v3.1.1/docs/MigrationV1toV2.md) (kept in the v3.1.1 tag) for detailed instructions.

---

## Versioning

We follow [Semantic Versioning](https://semver.org/):

- **Major**: Breaking changes
- **Minor**: New features (backward compatible)
- **Patch**: Bug fixes and minor improvements

## Support

- [Discord Community](https://discord.gg/HDCt9MjyMJ)
- [GitHub Issues](https://github.com/hhftechnology/traefik-log-dashboard/issues)
