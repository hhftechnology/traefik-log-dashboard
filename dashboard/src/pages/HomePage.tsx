import { Link } from '@tanstack/react-router';
import { Activity, BarChart3, Terminal, Server, Gauge, Shield, GitFork as Github } from 'lucide-react';
import { DiscordIcon } from '@/components/icons/BrandIcons';
import { cn } from '@/yads/lib/cn';
import { focusRing } from '@/yads/lib/focus';
import { Card } from '@/yads/components/Card';
import { Button } from '@/yads/components/Button';
import { useConfig } from '@/utils/contexts/ConfigContext';

const headerLink = cn(
  'flex items-center gap-2 rounded-button p-2 text-content-primary transition-colors hover:bg-surface-canvas-overlay sm:px-3',
  focusRing,
);

export default function HomePage() {
  const { config } = useConfig();
  const showDemoPage = config.showDemoPage;
  // skipIntroPage is handled by the route before this page renders (App.tsx).

  return (
    <div className="min-h-screen bg-surface-canvas">
      <header className="sticky top-0 z-50 border-b border-surface-border bg-surface-background-primary">
        <div className="max-w-7xl mx-auto px-4 sm:px-6 lg:px-8 py-4">
          <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-3">
            <div className="flex items-center gap-3">
              <Activity className="size-8 text-content-emphasized" />
              <h1 className="text-xl font-bold text-content-emphasized sm:text-2xl">Traefik Log Dashboard</h1>
            </div>
            <div className="flex flex-wrap items-center gap-2 sm:gap-3">
              <a
                href="https://github.com/hhftechnology/traefik-log-dashboard"
                target="_blank"
                rel="noopener noreferrer"
                className={headerLink}
                aria-label="GitHub"
              >
                <Github className="w-5 h-5" />
                <span className="text-sm font-medium hidden sm:inline">GitHub</span>
              </a>

              <a
                href="https://discord.gg/HDCt9MjyMJ"
                target="_blank"
                rel="noopener noreferrer"
                className={headerLink}
                aria-label="Discord"
              >
                <DiscordIcon className="size-5" />
                <span className="text-sm font-medium hidden sm:inline">Discord</span>
              </a>

              {showDemoPage && (
                <Button render={<Link to="/dashboard/demo" />} appearance="secondary">Demo</Button>
              )}
              <Button render={<Link to="/dashboard" />}>Launch Dashboard</Button>
            </div>
          </div>
        </div>
      </header>

      <div className="max-w-7xl mx-auto px-4 sm:px-6 lg:px-8 py-12 sm:py-20">
        <main>
        <div className="text-center mb-16">
          <h2 className="mb-6 text-3xl font-extrabold text-content-emphasized sm:text-5xl">
            Real-time Traefik Log Analytics
          </h2>
          <p className="text-lg text-content-subtle sm:text-xl max-w-3xl mx-auto mb-10">
            Monitor and analyze your Traefik access logs with a powerful, modern dashboard featuring
            real-time metrics, interactive charts, and comprehensive insights.
          </p>
          <div className="flex flex-wrap items-center justify-center gap-4">
            <Button render={<Link to="/dashboard" />} size="large" className="text-lg px-8">View Dashboard</Button>
            {showDemoPage && (
              <Button render={<Link to="/dashboard/demo" />} size="large" appearance="secondary" className="text-lg px-8">Try Demo</Button>
            )}
          </div>
        </div>

        <div className="grid md:grid-cols-3 gap-8 mb-20">
          <Card padding={0} className="gap-0 p-6 sm:p-8">
            <div className="size-12 rounded-container-inner bg-surface-background-subtle flex items-center justify-center mb-6">
              <Server className="size-6 text-content-emphasized" />
            </div>
            <h3 className="text-xl font-semibold text-content-emphasized mb-3">Analytics Agent</h3>
            <p className="text-content-subtle mb-6">
              High-performance backend agent written in Go for parsing and analyzing Traefik logs with minimal resource usage.
            </p>
            <ul className="space-y-2 text-sm text-content-subtle">
              <li className="flex items-start">
                <span className="mr-2 text-content-emphasized">•</span>
                Parses 100k+ lines/second
              </li>
              <li className="flex items-start">
                <span className="mr-2 text-content-emphasized">•</span>
                GeoIP lookups included
              </li>
              <li className="flex items-start">
                <span className="mr-2 text-content-emphasized">•</span>
                System resource monitoring
              </li>
              <li className="flex items-start">
                <span className="mr-2 text-content-emphasized">•</span>
                Bearer token authentication
              </li>
            </ul>
          </Card>

          <Card padding={0} className="gap-0 p-6 sm:p-8">
            <div className="size-12 rounded-container-inner bg-surface-background-subtle flex items-center justify-center mb-6">
              <BarChart3 className="size-6 text-content-emphasized" />
            </div>
            <h3 className="text-xl font-semibold text-content-emphasized mb-3">Web Dashboard</h3>
            <p className="text-content-subtle mb-6">
              Modern web-based dashboard with interactive charts and real-time updates.
            </p>
            <ul className="space-y-2 text-sm text-content-subtle">
              <li className="flex items-start">
                <span className="mr-2 text-content-emphasized">•</span>
                Real-time metrics updates
              </li>
              <li className="flex items-start">
                <span className="mr-2 text-content-emphasized">•</span>
                Interactive charts & graphs
              </li>
              <li className="flex items-start">
                <span className="mr-2 text-content-emphasized">•</span>
                Geographic distribution maps
              </li>
              {showDemoPage && (
                <li className="flex items-start">
                  <span className="mr-2 text-content-emphasized">•</span>
                  Demo mode available
                </li>
              )}
            </ul>
          </Card>

          <Card padding={0} className="gap-0 p-6 sm:p-8">
            <div className="size-12 rounded-container-inner bg-surface-background-subtle flex items-center justify-center mb-6">
              <Terminal className="size-6 text-content-emphasized" />
            </div>
            <h3 className="text-xl font-semibold text-content-emphasized mb-3">CLI Dashboard</h3>
            <p className="text-content-subtle mb-6">
              Terminal-based dashboard with Bubble Tea UI for monitoring logs directly from your command line.
            </p>
            <ul className="space-y-2 text-sm text-content-subtle">
              <li className="flex items-start">
                <span className="mr-2 text-content-emphasized">•</span>
                Beautiful terminal UI
              </li>
              <li className="flex items-start">
                <span className="mr-2 text-content-emphasized">•</span>
                Direct log file reading
              </li>
              <li className="flex items-start">
                <span className="mr-2 text-content-emphasized">•</span>
                Agent connection support
              </li>
              <li className="flex items-start">
                <span className="mr-2 text-content-emphasized">•</span>
                Lightweight & fast
              </li>
            </ul>
          </Card>
        </div>

        <div className="rounded-container-outer bg-surface-background-subtle px-4 py-12 sm:px-6 sm:py-20 lg:px-8">
          <h2 className="text-3xl font-bold text-center text-content-emphasized mb-12">
            Comprehensive Metrics
          </h2>
          <div className="grid md:grid-cols-3 gap-8 max-w-6xl mx-auto">
            <div className="text-center">
              <div className="inline-flex items-center justify-center size-16 rounded-full bg-surface-background-primary mb-4">
                <Gauge className="size-8 text-content-emphasized" />
              </div>
              <h3 className="text-lg font-semibold text-content-emphasized mb-2">Performance</h3>
              <p className="text-content-subtle">
                Track request rates, response times, and P95/P99 percentiles
              </p>
            </div>
            <div className="text-center">
              <div className="inline-flex items-center justify-center size-16 rounded-full bg-surface-background-primary mb-4">
                <Shield className="size-8 text-content-emphasized" />
              </div>
              <h3 className="text-lg font-semibold text-content-emphasized mb-2">Status Codes</h3>
              <p className="text-content-subtle">
                Monitor 2xx/3xx/4xx/5xx status codes and error rates
              </p>
            </div>
            <div className="text-center">
              <div className="inline-flex items-center justify-center size-16 rounded-full bg-surface-background-primary mb-4">
                <Activity className="size-8 text-content-emphasized" />
              </div>
              <h3 className="text-lg font-semibold text-content-emphasized mb-2">Services</h3>
              <p className="text-content-subtle">
                Analyze top routes, backends, routers, and geographic data
              </p>
            </div>
          </div>
        </div>
        </main>
      </div>

      <footer className="border-t border-surface-border bg-surface-background-primary py-8">
        <div className="max-w-7xl mx-auto px-4 sm:px-6 lg:px-8 text-center text-sm text-content-subtle">
          <p>Traefik Log Dashboard - Open Source Monitoring Solution</p>
        </div>
      </footer>
    </div>
  );
}
