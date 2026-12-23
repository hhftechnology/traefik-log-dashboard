import { AgentProvider } from '@/utils/contexts/AgentContext';
import { FilterProvider } from '@/utils/contexts/FilterContext';
import { ConfigProvider } from '@/utils/contexts/ConfigContext';
import { LogProvider } from '@/utils/contexts/LogContext';
import { Toast } from '@/yads/components/Toast';
import { toastManager } from '@/utils/toast';

export default function Providers({ children }: { children: React.ReactNode }) {
  // Theme: the app-owned store started in main.tsx replaced the old theme library.
  // Toasts: one YADS stack for the whole app, fed by utils/toast.ts.
  return (
    <Toast.Provider toastManager={toastManager}>
      <ConfigProvider>
        <AgentProvider>
          <FilterProvider>
            <LogProvider>
              {children}
            </LogProvider>
          </FilterProvider>
        </AgentProvider>
      </ConfigProvider>
      <Toast.Viewport />
    </Toast.Provider>
  );
}
