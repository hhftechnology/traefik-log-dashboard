import { AgentProvider } from '@/utils/contexts/AgentContext';
import { FilterProvider } from '@/utils/contexts/FilterContext';
import { ConfigProvider } from '@/utils/contexts/ConfigContext';
import { Toast } from '@/yads/components/Toast';
import { toastManager } from '@/utils/toast';

export default function Providers({ children }: { children: React.ReactNode }) {
  // Theme: the app-owned store started in main.tsx replaced the old theme library.
  // Toasts: one YADS stack for the whole app, fed by utils/toast.ts.
  // The log stream's provider wraps the dashboard route only (App.tsx).
  return (
    <Toast.Provider toastManager={toastManager}>
      <ConfigProvider>
        <AgentProvider>
          <FilterProvider>
            {children}
          </FilterProvider>
        </AgentProvider>
      </ConfigProvider>
      <Toast.Viewport />
    </Toast.Provider>
  );
}
