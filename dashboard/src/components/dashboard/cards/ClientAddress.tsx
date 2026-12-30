// One client address as the server reads it (normalized by ip-utils.ts,
// T14.3): every group of an IPv6 address is kept (issue 232). The text is
// selectable, a long address wraps rather than being cut, so the text a
// screen reader reads is the full value, the tooltip repeats it, and a button
// named with the whole address copies it.
import { useState } from 'react';
import { Check, Copy } from 'lucide-react';
import { Button } from '@/yads/components/Button';

export interface ClientAddressProps {
  /** The normalized address, shown exactly as given. */
  address: string;
  /** Leave out the copy button, for a dense list. */
  copyable?: boolean;
}

export default function ClientAddress({ address, copyable = true }: ClientAddressProps) {
  const [copied, setCopied] = useState(false);
  const canCopy = copyable && typeof navigator !== 'undefined' && Boolean(navigator.clipboard?.writeText);

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(address);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false);
    }
  };

  return (
    <span className="inline-flex max-w-full items-center gap-1" data-testid="client-address">
      <span
        className="font-mono text-xs break-all select-text"
        title={address}
        data-address={address}
      >
        {address}
      </span>
      {canCopy && (
        <Button
          appearance="ghost"
          size="small"
          startIcon={copied ? Check : Copy}
          aria-label={copied ? `Copied ${address}` : `Copy ${address}`}
          onClick={copy}
        />
      )}
    </span>
  );
}
