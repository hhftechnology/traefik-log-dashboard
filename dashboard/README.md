# Dashboard web app

The web app of Traefik Log Dashboard: React 19, TanStack Router, Tailwind CSS 4 and Vite, in TypeScript. The Go server in [`../server`](../server/README.md) serves the built files and the API. To install the dashboard, start with the [main README](../README.md#quick-start); the server's settings are in the [server README](../server/README.md#settings).

## Develop

You need Node.js 24 and pnpm 12 (the version pinned in `packageManager` in `package.json`; npm and yarn are not used).

```bash
pnpm install --frozen-lockfile
pnpm run dev
```

The development server listens on `http://localhost:5173` only, and passes `/api` requests to the dashboard server at `http://127.0.0.1:3000`. Set `VITE_DEV_API_TARGET` to send them somewhere else, and `VITE_BASE_PATH` (for example `/tld/`) to serve the app under a sub-path.

`/dashboard/demo` shows the dashboard with made-up data and needs neither an agent nor an account.

## Build and check

| Command | What it does |
| --- | --- |
| `pnpm run build` | type checks and builds into `dist/` |
| `pnpm run lint` | ESLint, and the checks of the vendored design system |
| `pnpm run test:unit` | unit tests, in Node |
| `pnpm run test:components` | component tests, in a real browser |
| `pnpm run test:e2e` | end-to-end tests against production builds |
| `pnpm run generate:api` | rewrites `src/api/schema.d.ts` from `../api/openapi.yaml` |

`../scripts/check.sh web` runs them the way continuous integration does.

## Where things are

| Folder | Contents |
| --- | --- |
| `src/pages` | one file per page |
| `src/components` | the parts pages are made of |
| `src/yads` | the vendored YADS design system |
| `src/api` | the API client and its generated types |
| `src/hooks`, `src/utils` | data reading, stores and helpers |
| `tests/ui` | end-to-end tests |

The app gets its settings from `runtime-config.js`, which the server writes; the fields are `ClientSettings` in `../api/openapi.yaml`.

## Theme

The app uses the YADS theme (`src/yads/styles/theme.css`, vendored at a pinned commit) on Tailwind CSS 4. Light, dark or system mode is kept per browser by `src/utils/stores/theme-store.ts`. See `src/yads/YADS-MANIFEST.json` for the pinned YADS commit and `scripts/yads-vendor.mjs` to update it.

## License

[AGPL-3.0](../LICENSE), like the rest of the project.
