// Fixture for scripts/legacy-import-guard.sh: every import below is one the
// guard must reject. Not part of the build, the type-check or the lint run.
import * as Dialog from '@radix-ui/react-dialog';
import { cva } from 'class-variance-authority';
import { Command } from 'cmdk';
import { toast } from 'sonner';
import { useTheme } from 'next-themes';
import { Button } from '@/components/ui/button';

export const fixture = [Dialog, cva, Command, toast, useTheme, Button];

// Unreviewed visual tokens the guard must also reject.
export const Tokens = () => (
  <div className="bg-blue-500 dark:bg-stone-900" style={{ color: '#ff0000' }} />
);
