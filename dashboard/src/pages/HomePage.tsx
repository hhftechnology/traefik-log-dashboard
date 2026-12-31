import { Link } from '@tanstack/react-router';
import { BarChart3, FolderGit2, Server, Terminal, type LucideIcon } from 'lucide-react';
import { BrandMark } from '@/components/brand/BrandMark';
import { DiscordIcon } from '@/components/icons/BrandIcons';
import { Button } from '@/yads/components/Button';
import { Card } from '@/yads/components/Card';
import { Icon } from '@/yads/components/Icon';
import { Heading, Text } from '@/yads/components/Text';
import { useConfig } from '@/utils/contexts/ConfigContext';
import { PRODUCT_NAME, PROJECT_URLS } from '@/utils/project-links';

interface Part {
  icon: LucideIcon;
  title: string;
  description: string;
  points: string[];
}

const PARTS: Part[] = [
  {
    icon: Server,
    title: 'Analytics agent',
    description: 'A small Go service that reads and parses Traefik’s access logs next to your proxy.',
    points: ['Parses 100k+ lines/second', 'GeoIP lookups included', 'System resource monitoring', 'Bearer token authentication'],
  },
  {
    icon: BarChart3,
    title: 'Web dashboard',
    description: 'Requests, errors, latency and places in the browser, updated as they happen.',
    points: ['Real-time metrics updates', 'Interactive charts and graphs', 'A globe of where requests come from', 'P95 and P99 response times'],
  },
  {
    icon: Terminal,
    title: 'CLI dashboard',
    description: 'The same logs in your terminal, for a server you are already signed in to.',
    points: ['Bubble Tea interface', 'Direct log file reading', 'Agent connection support', 'Lightweight and fast'],
  },
];

const external = (href: string) => <a href={href} target="_blank" rel="noopener noreferrer" />;

export default function HomePage() {
  const { config } = useConfig();
  const showDemoPage = config.showDemoPage;
  // skipIntroPage is handled by the route before this page renders (App.tsx).

  return (
    <div className="min-h-screen bg-surface-canvas">
      <header className="border-b border-surface-border bg-surface-background-primary">
        <div className="mx-auto flex max-w-6xl flex-wrap items-center justify-between gap-3 px-4 py-3">
          <div className="flex items-center gap-3">
            <BrandMark className="w-12" />
            <Heading level={1} size="lg" color="inherit" className="text-brand-navy">
              {PRODUCT_NAME}
            </Heading>
          </div>
          <nav aria-label="Project" className="flex items-center gap-1">
            <Button render={external(PROJECT_URLS.source)} appearance="ghost" startIcon={FolderGit2} aria-label="GitHub (opens in new tab)">
              <span className="max-sm:sr-only">GitHub</span>
            </Button>
            <Button render={external(PROJECT_URLS.discord)} appearance="ghost" aria-label="Discord (opens in new tab)">
              <DiscordIcon className="size-4" />
              <span className="max-sm:sr-only">Discord</span>
            </Button>
          </nav>
        </div>
      </header>

      <main className="mx-auto flex max-w-6xl flex-col gap-12 px-4 py-12 sm:py-20">
        <div className="mx-auto flex max-w-2xl flex-col items-center gap-4 text-center">
          <Heading level={2} size="4xl" className="text-balance">
            See what Traefik is serving, as it happens
          </Heading>
          <Text render={<p />} size="lg" color="subtle" className="text-balance">
            Requests, errors, response times and visitors from your Traefik access logs, in one place.
          </Text>
          <div className="mt-2 flex flex-wrap items-center justify-center gap-2">
            {showDemoPage && (
              <Button render={<Link to="/dashboard/demo" />} size="large" appearance="secondary">
                Try the demo
              </Button>
            )}
            <Button render={<Link to="/dashboard" />} size="large">
              View dashboard
            </Button>
          </div>
        </div>

        <div className="grid gap-4 md:grid-cols-3">
          {PARTS.map((part) => (
            <Card key={part.title} padding={4}>
              <div className="flex items-center gap-2">
                <Icon icon={part.icon} className="text-content-subtle" />
                <Heading level={3} size="base">
                  {part.title}
                </Heading>
              </div>
              <Text render={<p />} color="subtle">
                {part.description}
              </Text>
              <ul className="flex list-disc flex-col gap-1 pl-4 text-sm text-content-subtle">
                {part.points.map((point) => (
                  <li key={point}>{point}</li>
                ))}
              </ul>
            </Card>
          ))}
        </div>
      </main>

      <footer className="border-t border-surface-border py-6 text-center">
        <Text size="sm" color="subtle">
          {PRODUCT_NAME} · open source, by HHF Technology
        </Text>
      </footer>
    </div>
  );
}
