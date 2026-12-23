// A titled dashboard section on the YADS Card surface.
//
// Replaces the legacy shadcn card. The surface, border,
// radius and colors come from YADS Card; this file only adds the header, title,
// description, content and footer slots the dashboard sections already use, so
// moving a section here is an import swap and not a layout change. T17.x moves
// sections to YADS ContentBlock headers when it redesigns them.
import type { ComponentPropsWithRef } from 'react';
import { Card as YadsCard } from '@/yads/components/Card';
import { cn } from '@/yads/lib/cn';

type DivProps = ComponentPropsWithRef<'div'>;

export function Card({ className, children, ...props }: DivProps) {
  return (
    <YadsCard padding={0} className={cn('gap-0', className)} {...props}>
      {children}
    </YadsCard>
  );
}

export function CardHeader({ className, ...props }: DivProps) {
  return <div className={cn('flex flex-col gap-1.5 p-6', className)} {...props} />;
}

export function CardTitle({ className, ...props }: ComponentPropsWithRef<'h3'>) {
  return (
    <h3
      className={cn('text-2xl font-semibold leading-none tracking-tight text-content-primary', className)}
      {...props}
    />
  );
}

export function CardDescription({ className, ...props }: ComponentPropsWithRef<'p'>) {
  return <p className={cn('text-sm text-content-subtle', className)} {...props} />;
}

export function CardContent({ className, ...props }: DivProps) {
  return <div className={cn('p-6 pt-0', className)} {...props} />;
}

export function CardFooter({ className, ...props }: DivProps) {
  return <div className={cn('flex items-center p-6 pt-0', className)} {...props} />;
}
