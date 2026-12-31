import DemoDashboardClient from '@/features/demo/DemoDashboardClient';

// The route only loads this page when the runtime config allows the demo
// (showDemoPage); otherwise it answers not-found first (App.tsx).
export default function DemoDashboardPage() {
  return <DemoDashboardClient />;
}
