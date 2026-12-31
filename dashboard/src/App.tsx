import {
  RouterProvider,
  createRootRoute,
  createRoute,
  createRouter,
  Navigate,
  notFound,
  Outlet,
  redirect,
  useRouterState,
} from '@tanstack/react-router';
import { AppLayout } from '@/layouts/AppLayout';
import HomePage from '@/pages/HomePage';
import DashboardPage from '@/pages/DashboardPage';
import DemoDashboardPage from '@/pages/DemoDashboardPage';
import SettingsPage from '@/pages/SettingsPage';
import SettingsAgentsPage from '@/pages/SettingsAgentsPage';
import SettingsAlertsPage from '@/pages/SettingsAlertsPage';
import SettingsFiltersPage from '@/pages/SettingsFiltersPage';
import SettingsAccountPage from '@/pages/SettingsAccountPage';
import SignInPage from '@/pages/SignInPage';
import SetupPage from '@/pages/SetupPage';
import NotFoundPage from '@/pages/NotFoundPage';
import { SessionUnavailable } from '@/components/layout/SessionUnavailable';
import { RouteError } from '@/components/layout/RouteError';
import { useSession } from '@/hooks/useSession';
import { sessionStore } from '@/utils/stores/session-store';
import { routerBasePath, safeNext } from '@/utils/base-path';
import { getRuntimeConfig } from '@/utils/config/runtime-config';
import { parseDashboardSearch } from '@/utils/explore';
import { LogProvider } from '@/utils/contexts/LogContext';

const rootRoute = createRootRoute({
  component: () => (
    <AppLayout>
      <Outlet />
    </AppLayout>
  ),
  notFoundComponent: NotFoundPage,
});

// Public pages: the landing page, the demo, sign-in and first-admin setup.

// With skipIntroPage on, the landing page sends the user straight to where
// they would end up, in one redirect: the dashboard when signed in, sign-in
// (returning to the dashboard) when not, setup on a new install. The check
// runs before the page renders, so the intro never flashes. If the session
// cannot be read, the dashboard route shows that state itself.
const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/',
  beforeLoad: async () => {
    if (!getRuntimeConfig().skipIntroPage) return;
    const session = await sessionStore().ensure();
    if (session.status === 'setup-required') throw redirect({ to: '/setup', replace: true });
    if (session.status === 'signed-out') {
      throw redirect({ to: '/sign-in', search: { next: '/dashboard' }, replace: true });
    }
    throw redirect({ to: '/dashboard', replace: true });
  },
  component: HomePage,
});

// With showDemoPage off the demo does not exist: the route answers not-found
// before anything renders, and every link to it is hidden.
const dashboardDemoRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/dashboard/demo',
  validateSearch: parseDashboardSearch,
  beforeLoad: () => {
    if (!getRuntimeConfig().showDemoPage) throw notFound();
  },
  component: DemoDashboardPage,
});

export interface SignInSearch {
  next?: string;
  oidc_error?: string;
}

const signInRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/sign-in',
  validateSearch: (search: Record<string, unknown>): SignInSearch => ({
    next: typeof search.next === 'string' ? search.next : undefined,
    oidc_error: typeof search.oidc_error === 'string' ? search.oidc_error : undefined,
  }),
  beforeLoad: async ({ search }) => {
    const session = await sessionStore().ensure();
    if (session.status === 'setup-required') throw redirect({ to: '/setup' });
    if (session.status === 'signed-in') throw redirect({ href: safeNext(search.next) });
  },
  component: SignInPage,
});

const setupRoute = createRoute({ getParentRoute: () => rootRoute, path: '/setup', component: SetupPage });

// Everything else needs a session. The check runs before the page loads, and
// the layout keeps watching: a 401 from any call, or sign-out in another tab,
// sends the user to sign-in with the page they were on.
const signedInRoute = createRoute({
  getParentRoute: () => rootRoute,
  id: 'signed-in',
  beforeLoad: async ({ location }) => {
    const session = await sessionStore().ensure();
    if (session.status === 'setup-required') throw redirect({ to: '/setup' });
    if (session.status === 'signed-out') {
      throw redirect({ to: '/sign-in', search: { next: safeNext(location.href) } });
    }
  },
  component: SignedInLayout,
});

function SignedInLayout() {
  const { status } = useSession();
  const href = useRouterState({ select: (state) => state.location.href });
  const pathname = useRouterState({ select: (state) => state.location.pathname });
  // Already on the way to sign-in or setup: a second redirect from here would
  // replace `next` with the sign-in page itself.
  if (status !== 'signed-in' && (pathname === '/sign-in' || pathname === '/setup')) return null;
  if (status === 'signed-out') return <Navigate to="/sign-in" search={{ next: safeNext(href) }} replace />;
  if (status === 'setup-required') return <Navigate to="/setup" replace />;
  if (status !== 'signed-in') return <SessionUnavailable />;
  return <Outlet />;
}

// The live log stream runs only while the dashboard is shown: leaving it
// unmounts LogProvider, which closes the stream (T17.4).
function DashboardWithLogs() {
  return (
    <LogProvider>
      <DashboardPage />
    </LogProvider>
  );
}

const dashboardRoute = createRoute({
  getParentRoute: () => signedInRoute,
  path: '/dashboard',
  validateSearch: parseDashboardSearch,
  component: DashboardWithLogs,
});
const settingsRoute = createRoute({ getParentRoute: () => signedInRoute, path: '/settings', component: SettingsPage });
const settingsAgentsRoute = createRoute({
  getParentRoute: () => signedInRoute,
  path: '/settings/agents',
  component: SettingsAgentsPage,
});
const settingsAlertsRoute = createRoute({
  getParentRoute: () => signedInRoute,
  path: '/settings/alerts',
  component: SettingsAlertsPage,
});
const settingsFiltersRoute = createRoute({
  getParentRoute: () => signedInRoute,
  path: '/settings/filters',
  component: SettingsFiltersPage,
});
const settingsAccountRoute = createRoute({
  getParentRoute: () => signedInRoute,
  path: '/settings/account',
  component: SettingsAccountPage,
});

const routeTree = rootRoute.addChildren([
  indexRoute,
  dashboardDemoRoute,
  signInRoute,
  setupRoute,
  signedInRoute.addChildren([
    dashboardRoute,
    settingsRoute,
    settingsAgentsRoute,
    settingsAlertsRoute,
    settingsFiltersRoute,
    settingsAccountRoute,
  ]),
]);

// The base path comes from the runtime config the dashboard server writes
// (DASHBOARD_BASE_PATH), so one build serves at / and behind a path prefix.
const router = createRouter({
  routeTree,
  basepath: routerBasePath(),
  defaultErrorComponent: RouteError,
  defaultNotFoundComponent: NotFoundPage,
});

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router;
  }
}

export default function App() {
  return <RouterProvider router={router} />;
}
