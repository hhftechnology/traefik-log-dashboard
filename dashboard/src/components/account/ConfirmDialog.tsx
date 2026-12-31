import { useState, type ReactNode } from 'react';
import { AlertDialog } from '@/yads/components/AlertDialog';
import { Button } from '@/yads/components/Button';

/**
 * A YADS AlertDialog for something that cannot be undone. The trigger is the
 * caller's button; the action runs only on the dialog's own confirm button.
 */
export function ConfirmDialog({
  trigger,
  title,
  description,
  confirmLabel,
  onConfirm,
}: {
  trigger: ReactNode;
  title: string;
  description: ReactNode;
  confirmLabel: string;
  onConfirm: () => Promise<void>;
}) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const confirm = async () => {
    setBusy(true);
    try {
      await onConfirm();
      setOpen(false);
    } finally {
      setBusy(false);
    }
  };
  return (
    <AlertDialog open={open} onOpenChange={setOpen}>
      <AlertDialog.Trigger render={trigger as React.ReactElement} />
      <AlertDialog.Popup width={440}>
        <AlertDialog.Title>{title}</AlertDialog.Title>
        <AlertDialog.Description>{description}</AlertDialog.Description>
        <div className="mt-4 flex justify-end gap-2">
          <AlertDialog.Close render={<Button appearance="secondary">Cancel</Button>} />
          <Button appearance="destructive" onClick={confirm} disabled={busy}>
            {confirmLabel}
          </Button>
        </div>
      </AlertDialog.Popup>
    </AlertDialog>
  );
}
