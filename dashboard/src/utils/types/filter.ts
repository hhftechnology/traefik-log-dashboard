// dashboard/lib/types/filter.ts

export interface FilterCondition {
  id: string;
  name: string;
  enabled: boolean;
  /**
   * What the condition looks at. Typed conditions read a fixed field:
   * ip (an address or CIDR range, IPv4 or IPv6), status (a code or a class
   * such as 4xx), response-time (milliseconds), service, router, path,
   * user-agent, country (ISO code), and missing-route (no router or no
   * service, value unused). custom and city read `field`.
   */
  type:
    | 'ip'
    | 'status'
    | 'user-agent'
    | 'custom'
    | 'country'
    | 'city'
    | 'response-time'
    | 'missing-route'
    | 'service'
    | 'router'
    | 'path';
  operator: 'equals' | 'contains' | 'starts_with' | 'ends_with' | 'regex' | 'not_equals' | 'greater_than' | 'less_than';
  field: string;
  value: string;
  description?: string;
  mode?: 'exclude' | 'include';  // exclude = hide matching logs, include = show ONLY matching logs
}

export interface ProxySettings {
  enableCFHeaders: boolean;
  enableXForwardedFor: boolean;
  enableXRealIP: boolean;
  customHeaders: string[];
  replaceClientIP: boolean;
}

export interface FilterSettings {
  excludedIPs: string[];
  excludeUnknownIPs: boolean;
  excludePrivateIPs: boolean;
  excludeUnknownRoutersServices: boolean;
  proxySettings: ProxySettings;
  customConditions: FilterCondition[];
  excludeStatusCodes: number[];
  excludeBots: boolean;
  excludePaths: string[];
  hideInternalTraffic: boolean;
  internalIPRanges: string[];
  /** Service names whose requests are hidden everywhere (#60). */
  hiddenServices: string[];
}

export const defaultFilterSettings: FilterSettings = {
  excludedIPs: [],
  excludeUnknownIPs: false,
  excludePrivateIPs: false,
  excludeUnknownRoutersServices: false,
  proxySettings: {
    enableCFHeaders: true,
    enableXForwardedFor: true,
    enableXRealIP: true,
    customHeaders: [],
    replaceClientIP: false,
  },
  customConditions: [],
  excludeStatusCodes: [],
  excludeBots: false,
  excludePaths: [],
  hideInternalTraffic: false,
  internalIPRanges: [],
  hiddenServices: [],
};
