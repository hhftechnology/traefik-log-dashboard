// Traefik Log Types
export interface TraefikLog {
  ClientAddr: string;
  ClientHost: string;
  ClientPort: string;
  ClientUsername: string;
  DownstreamContentSize: number;
  DownstreamStatus: number;
  Duration: number;
  OriginContentSize: number;
  OriginDuration: number;
  OriginStatus: number;
  Overhead: number;
  RequestAddr: string;
  RequestContentSize: number;
  RequestCount: number;
  RequestHost: string;
  RequestMethod: string;
  RequestPath: string;
  RequestPort: string;
  RequestProtocol: string;
  RequestScheme: string;
  RetryAttempts: number;
  RouterName: string;
  ServiceAddr: string;
  ServiceName: string;
  ServiceURL: string;
  StartLocal: string;
  StartUTC: string;
  entryPointName: string;
  RequestReferer?: string;
  RequestUserAgent?: string;
  // Request headers (from Traefik request_ prefix)
  "request_CF-Connecting-IP"?: string;
  "request_X-Forwarded-For"?: string;
  "request_X-Real-IP"?: string;
  // Response headers
  "downstream_Content-Type"?: string;
  // Log metadata (present in error/info log entries)
  level?: string;
  msg?: string;
  time?: string;
  // GeoIP fields (added by enrichment)
  geoCountry?: string;
  geoCity?: string;
}

export interface AgentInfo {
  id: string;
  name: string;
  version: string;
}

// Dashboard Metrics Types
export interface RequestMetrics {
  total: number;
  perSecond: number;
  change: number;
}

export interface ResponseTimeMetrics {
  average: number;
  p95: number;
  p99: number;
  change: number;
  samples: number;
}

export interface StatusCodeMetrics {
  status2xx: number;
  status3xx: number;
  status4xx: number;
  status5xx: number;
  errorRate: number;
}

export interface RouteMetrics {
  path: string;
  count: number;
  avgDuration: number;
  method: string;
}

export interface BackendMetrics {
  name: string;
  requests: number;
  avgDuration: number;
  errorRate: number;
  url: string;
}

export interface RouterMetrics {
  name: string;
  requests: number;
  avgDuration: number;
  service: string;
}

export interface GeoLocation {
  country: string;
  city?: string;
  latitude?: number;
  longitude?: number;
  count: number;
}

export interface UserAgentMetrics {
  browser: string;
  count: number;
  percentage: number;
}

export interface TimeSeriesPoint {
  timestamp: string;
  /** Null when nothing is known for the point; charts leave a gap. */
  value: number | null;
  label?: string;
}

export interface ErrorLog {
  timestamp: string;
  level: string;
  message: string;
}

export interface AddressMetric {
  addr: string;
  count: number;
}

export interface HostMetric {
  host: string;
  count: number;
}

export interface ClientMetric {
  ip: string;
  count: number;
}

// Chart Data Types
export interface ChartData {
  labels: string[];
  datasets: ChartDataset[];
}

export interface ChartDataset {
  label: string;
  data: number[];
  backgroundColor?: string | string[];
  borderColor?: string | string[];
  borderWidth?: number;
  fill?: boolean;
  tension?: number;
}

// Dashboard State Types
export interface DashboardMetrics {
  requests: RequestMetrics;
  responseTime: ResponseTimeMetrics;
  statusCodes: StatusCodeMetrics;
  topRoutes: RouteMetrics[];
  backends: BackendMetrics[];
  routers: RouterMetrics[];
  geoLocations: GeoLocation[];
  userAgents: UserAgentMetrics[];
  timeline: TimeSeriesPoint[];
  errors: ErrorLog[];
  logs: TraefikLog[];
  topRequestAddresses: AddressMetric[];
  topRequestHosts: HostMetric[];
  topClientIPs: ClientMetric[];
}

// Config Types
export interface DashboardConfig {
  refreshInterval: number;
  maxLogs: number;
  agentUrl: string;
  authToken?: string;
  demoMode: boolean;
}

// Filter Types
export interface LogFilter {
  method?: string[];
  status?: number[];
  router?: string[];
  service?: string[];
  timeRange?: TimeRange;
  search?: string;
}

export interface TimeRange {
  start: Date;
  end: Date;
}

// UI Component Props Types
export interface CardProps {
  title: string;
  value: string | number;
  change?: number;
  icon?: React.ReactNode;
  trend?: 'up' | 'down' | 'neutral';
  loading?: boolean;
}

export interface ChartProps {
  data: ChartData;
  height?: number;
  loading?: boolean;
  options?: Record<string, unknown>;
}

// Types generated from the v1 API contract. Call sites move to these as
// each section is migrated; this import keeps the @api alias resolving.
import type { components } from '@api/schema';

export type ApiVersion = components['schemas']['Version'];
