// App-wide notifications on the YADS Toast stack.
//
// Replaces the previous toast library. Contexts and pages raise toasts from event handlers and
// async callbacks, outside any component that could call YADS's useToast, so
// they go through one manager created here. Providers.tsx hands the same
// manager to <Toast.Provider> and renders the viewport once.
//
// Same call shape as before: toast.success(title, { description }) and
// toast.error(title, { description }). Errors stay until dismissed, as YADS
// does for its danger type, and like YADS they stay at normal priority so the
// dismiss button remains reachable; everything else closes on the default timer.
import { Toast } from '@/yads/components/Toast';

export const toastManager = Toast.createToastManager();

export interface ToastOptions {
  description?: string;
  /** Milliseconds before it closes; 0 keeps it until dismissed. */
  duration?: number;
}

function add(type: 'default' | 'success' | 'danger', title: string, options?: ToastOptions): string {
  return toastManager.add({
    type,
    title,
    description: options?.description,
    ...(type === 'danger' ? { timeout: 0 } : null),
    ...(options?.duration !== undefined ? { timeout: options.duration } : null),
  });
}

export const toast = {
  message: (title: string, options?: ToastOptions) => add('default', title, options),
  success: (title: string, options?: ToastOptions) => add('success', title, options),
  error: (title: string, options?: ToastOptions) => add('danger', title, options),
};
