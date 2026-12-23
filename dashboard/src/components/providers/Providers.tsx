import { AgentProvider } from '@/utils/contexts/AgentContext';
import { FilterProvider } from '@/utils/contexts/FilterContext';
import { ConfigProvider } from '@/utils/contexts/ConfigContext';
import { LogProvider } from '@/utils/contexts/LogContext';

export default function Providers({ children }: { children: React.ReactNode }) {
  // Theme: the app-owned store started in main.tsx replaced the old theme library.
  return (
    <>
      <ConfigProvider>
        <AgentProvider>
          <FilterProvider>
            <LogProvider>
              {children}
            </LogProvider>
          </FilterProvider>
        </AgentProvider>
      </ConfigProvider>
    </>
  );
}
