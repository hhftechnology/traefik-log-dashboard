import type { ReactNode } from 'react';
import { BrandMark } from '@/components/brand/BrandMark';
import { PRODUCT_NAME } from '@/utils/project-links';
import { Card } from '@/yads/components/Card';
import { ThemeControl } from '@/yads/components/ThemeControl';
import { useTheme } from '@/utils/stores/theme-store';

/** The frame of the sign-in and setup pages: one card, centered. */
export function AuthLayout({ title, description, children }: { title: string; description?: ReactNode; children: ReactNode }) {
  const { resolvedTheme, setTheme } = useTheme();
  return (
    <main className="flex min-h-screen flex-col items-center justify-center gap-6 bg-surface-canvas p-6">
      <div className="flex w-full max-w-sm items-center justify-between">
        <span className="flex items-center gap-2 font-semibold text-brand-navy">
          <BrandMark className="w-10" />
          {PRODUCT_NAME}
        </span>
        <ThemeControl theme={resolvedTheme} onThemeChange={setTheme} />
      </div>
      <Card className="w-full max-w-sm" padding={4}>
        <div className="flex flex-col gap-6">
          <div className="flex flex-col gap-1">
            <h1 className="text-xl font-semibold text-content-emphasized">{title}</h1>
            {description && <p className="text-sm text-content-subtle">{description}</p>}
          </div>
          {children}
        </div>
      </Card>
    </main>
  );
}
