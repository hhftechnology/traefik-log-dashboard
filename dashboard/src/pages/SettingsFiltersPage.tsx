// dashboard/app/settings/filters/page.tsx
import { useState, ChangeEvent } from 'react';
import { Link } from '@tanstack/react-router';
import { useFilters } from '@/utils/contexts/FilterContext';
import { FilterCondition } from '@/utils/types/filter';
import { describeCondition, parseIPPattern } from '@/utils/utils/filter-utils';
import { useSession } from '@/hooks/useSession';
import FilterBuilder from '@/components/filters/FilterBuilder';
import SavedFilterMenu from '@/components/filters/SavedFilterMenu';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/layout/SectionCard';
import { Button } from '@/yads/components/Button';
import { Badge } from '@/yads/components/Badge';
import {
  ChevronLeft,
  Filter,
  Plus,
  Trash2,
  Shield,
  Globe,
  Activity,
  AlertTriangle,
  RefreshCw,
  Save,
  X,
  Edit2,
  EyeOff,
  Bookmark,
} from 'lucide-react';

export default function FilterSettingsPage() {
  const { settings, updateSettings, resetSettings, addCustomCondition, removeCustomCondition, updateCustomCondition } = useFilters();

  const [newIP, setNewIP] = useState('');
  const [newInternalIPRange, setNewInternalIPRange] = useState('');
  const [newStatusCode, setNewStatusCode] = useState('');
  const [newPath, setNewPath] = useState('');
  const [newCustomHeader, setNewCustomHeader] = useState('');
  const [newHiddenService, setNewHiddenService] = useState('');
  const [ipError, setIpError] = useState<string | null>(null);
  const [rangeError, setRangeError] = useState<string | null>(null);
  const user = useSession().user;
  const [showCustomConditionForm, setShowCustomConditionForm] = useState(false);
  const [editingId, setEditingId] = useState<string | null>(null);
  const [saved, setSaved] = useState(false);

  // Addresses and ranges are kept in canonical form, so one written two ways is added once.
  const addressError = (raw: string, list: string[]): string | null => {
    const pattern = parseIPPattern(raw);
    if (!pattern) return 'Enter an IPv4 or IPv6 address, or a range such as 198.51.100.0/24 or 2001:db8::/32.';
    if (list.some((entry) => (parseIPPattern(entry)?.canonical ?? entry) === pattern.canonical)) {
      return `${pattern.canonical} is already in the list.`;
    }
    return null;
  };

  const handleAddIP = () => {
    if (!newIP.trim()) return;
    const error = addressError(newIP, settings.excludedIPs);
    setIpError(error);
    if (error) return;
    updateSettings({
      excludedIPs: [...settings.excludedIPs, parseIPPattern(newIP)!.canonical],
    });
    setNewIP('');
    showSavedIndicator();
  };

  const handleRemoveIP = (ip: string) => {
    updateSettings({
      excludedIPs: settings.excludedIPs.filter((i) => i !== ip),
    });
    showSavedIndicator();
  };

  const handleAddInternalIPRange = () => {
    if (!newInternalIPRange.trim()) return;
    const error = addressError(newInternalIPRange, settings.internalIPRanges);
    setRangeError(error);
    if (error) return;
    updateSettings({
      internalIPRanges: [...settings.internalIPRanges, parseIPPattern(newInternalIPRange)!.canonical],
    });
    setNewInternalIPRange('');
    showSavedIndicator();
  };

  const handleAddHiddenService = () => {
    const service = newHiddenService.trim();
    if (!service) return;
    if (!settings.hiddenServices.some((s) => s.toLowerCase() === service.toLowerCase())) {
      updateSettings({ hiddenServices: [...settings.hiddenServices, service] });
    }
    setNewHiddenService('');
    showSavedIndicator();
  };

  const handleRemoveInternalIPRange = (range: string) => {
    updateSettings({
      internalIPRanges: settings.internalIPRanges.filter((r) => r !== range),
    });
    showSavedIndicator();
  };

  const handleAddStatusCode = () => {
    const code = parseInt(newStatusCode);
    if (!isNaN(code) && code >= 100 && code < 600) {
      updateSettings({
        excludeStatusCodes: [...settings.excludeStatusCodes, code],
      });
      setNewStatusCode('');
      showSavedIndicator();
    }
  };

  const handleRemoveStatusCode = (code: number) => {
    updateSettings({
      excludeStatusCodes: settings.excludeStatusCodes.filter((c) => c !== code),
    });
    showSavedIndicator();
  };

  const handleAddPath = () => {
    if (newPath.trim()) {
      updateSettings({
        excludePaths: [...settings.excludePaths, newPath.trim()],
      });
      setNewPath('');
      showSavedIndicator();
    }
  };

  const handleRemovePath = (path: string) => {
    updateSettings({
      excludePaths: settings.excludePaths.filter((p) => p !== path),
    });
    showSavedIndicator();
  };

  const handleAddCustomHeader = () => {
    if (newCustomHeader.trim()) {
      updateSettings({
        proxySettings: {
          ...settings.proxySettings,
          customHeaders: [...settings.proxySettings.customHeaders, newCustomHeader.trim()],
        },
      });
      setNewCustomHeader('');
      showSavedIndicator();
    }
  };

  const handleRemoveCustomHeader = (header: string) => {
    updateSettings({
      proxySettings: {
        ...settings.proxySettings,
        customHeaders: settings.proxySettings.customHeaders.filter((h) => h !== header),
      },
    });
    showSavedIndicator();
  };

  const editingCondition = settings.customConditions.find((c) => c.id === editingId) ?? null;

  const handleSubmitCondition = (condition: FilterCondition) => {
    if (editingId) {
      updateCustomCondition(editingId, condition);
    } else {
      addCustomCondition(condition);
    }
    setEditingId(null);
    setShowCustomConditionForm(false);
    showSavedIndicator();
  };

  const showSavedIndicator = () => {
    setSaved(true);
    setTimeout(() => setSaved(false), 2000);
  };

  const handleReset = () => {
    if (confirm('Are you sure you want to reset all filter settings to defaults? This cannot be undone.')) {
      resetSettings();
      showSavedIndicator();
    }
  };

  return (
    <div className="min-h-screen bg-background">
      {/* Header */}
      <div className="bg-card border-b border-border">
        <div className="container mx-auto px-4 py-6">
          <div className="flex items-center justify-between">
            <div className="flex items-center gap-4">
              <Button render={<Link to="/settings" />} appearance="ghost" startIcon={ChevronLeft} aria-label="Back to settings" />
              <div>
                <h1 className="text-2xl font-bold text-foreground flex items-center gap-2">
                  <Filter className="w-6 h-6 text-primary" />
                  Log Filters & Settings
                </h1>
                <p className="text-sm text-muted-foreground mt-1">
                  Configure filtering rules to control which logs appear in your dashboard
                </p>
              </div>
            </div>
            <div className="flex items-center gap-3">
              {saved && (
                <Badge color="green">
                  <Save className="w-3 h-3 mr-1" />
                  Saved
                </Badge>
              )}
              <Button
                onClick={handleReset}
                appearance="secondary"
                size="small"
              >
                <RefreshCw className="w-4 h-4 mr-2" />
                Reset All
              </Button>
            </div>
          </div>
        </div>
      </div>

      <div className="container mx-auto px-4 py-8">
        <div className="grid grid-cols-1 lg:grid-cols-2 gap-6">
          {/* IP Filtering */}
          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2">
                <Shield className="w-5 h-5 text-primary" />
                IP Address Filtering
              </CardTitle>
              <CardDescription>
                Exclude specific IPs or IP categories from the dashboard
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              {/* Toggle Options */}
              <div className="space-y-3">
                <label className="flex items-center justify-between p-3 bg-muted rounded-lg cursor-pointer hover:bg-accent">
                  <span className="text-sm font-medium text-foreground">
                    Exclude Unknown IPs
                  </span>
                  <input
                    type="checkbox"
                    checked={settings.excludeUnknownIPs}
                    onChange={(e: ChangeEvent<HTMLInputElement>) => {
                      updateSettings({ excludeUnknownIPs: e.target.checked });
                      showSavedIndicator();
                    }}
                    className="w-4 h-4"
                  />
                </label>

                <label className="flex items-center justify-between p-3 bg-muted rounded-lg cursor-pointer hover:bg-accent">
                  <span className="text-sm font-medium text-foreground">
                    Exclude Private IPs
                    <span className="block text-xs font-normal text-muted-foreground">
                      Private, loopback, link-local, carrier-grade NAT and IPv6 unique-local addresses, such as 10.0.0.0/8 and fd00::/8.
                    </span>
                  </span>
                  <input
                    type="checkbox"
                    checked={settings.excludePrivateIPs}
                    onChange={(e: ChangeEvent<HTMLInputElement>) => {
                      updateSettings({ excludePrivateIPs: e.target.checked });
                      showSavedIndicator();
                    }}
                    className="w-4 h-4"
                  />
                </label>

                <label className="flex items-center justify-between p-3 bg-muted rounded-lg cursor-pointer hover:bg-accent">
                  <span className="text-sm font-medium text-foreground">
                    Exclude Unknown Routers/Services
                  </span>
                  <input
                    type="checkbox"
                    checked={settings.excludeUnknownRoutersServices}
                    onChange={(e: ChangeEvent<HTMLInputElement>) => {
                      updateSettings({ excludeUnknownRoutersServices: e.target.checked });
                      showSavedIndicator();
                    }}
                    className="w-4 h-4"
                  />
                </label>
              </div>

              {/* Excluded IPs List */}
              <div>
                <label className="block text-sm font-medium text-foreground mb-2">
                  Excluded IP Addresses ({settings.excludedIPs.length})
                </label>
                <div className="flex gap-2 mb-3">
                  <input
                    type="text"
                    value={newIP}
                    onChange={(e: ChangeEvent<HTMLInputElement>) => setNewIP(e.target.value)}
                    onKeyPress={(e: React.KeyboardEvent<HTMLInputElement>) => e.key === 'Enter' && handleAddIP()}
                    placeholder="Address or range, such as 203.0.113.7 or 2001:db8::/32"
                    aria-label="Address or range to exclude"
                    aria-invalid={ipError ? true : undefined}
                    className="flex-1 px-3 py-2 border border-input rounded-lg text-sm bg-background text-foreground"
                  />
                  <Button onClick={handleAddIP} size="small" aria-label="Exclude this address">
                    <Plus className="w-4 h-4" />
                  </Button>
                </div>
                {ipError && <p role="alert" className="mb-2 text-xs text-destructive">{ipError}</p>}
                <div className="space-y-2 max-h-48 overflow-y-auto">
                  {settings.excludedIPs.length === 0 ? (
                    <p className="text-sm text-muted-foreground text-center py-4">
                      No IPs excluded
                    </p>
                  ) : (
                    settings.excludedIPs.map((ip) => (
                      <div
                        key={ip}
                        className="flex items-center justify-between p-2 bg-destructive-muted border border-destructive/30 rounded-lg"
                      >
                        <span className="text-sm font-mono text-foreground">{ip}</span>
                        <Button
                          onClick={() => handleRemoveIP(ip)}
                          aria-label={`Stop excluding ${ip}`}
                          appearance="ghost"
                          size="small"
                          className="h-6 w-6 p-0"
                        >
                          <X className="w-4 h-4 text-destructive" />
                        </Button>
                      </div>
                    ))
                  )}
                </div>
              </div>

              {/* Internal IP Ranges */}
              <div>
                <label className="block text-sm font-medium text-foreground mb-1">
                  Internal IP Ranges ({settings.internalIPRanges.length})
                </label>
                <p className="text-xs text-muted-foreground mb-2">
                  IPs or CIDR ranges filtered when &quot;Hide Internal Traffic&quot; is enabled
                </p>
                <div className="flex gap-2 mb-3">
                  <input
                    type="text"
                    value={newInternalIPRange}
                    onChange={(e: ChangeEvent<HTMLInputElement>) => setNewInternalIPRange(e.target.value)}
                    onKeyPress={(e: React.KeyboardEvent<HTMLInputElement>) => e.key === 'Enter' && handleAddInternalIPRange()}
                    placeholder="Address or range, such as 10.0.0.0/8 or fd00::/8"
                    aria-label="Internal address or range"
                    aria-invalid={rangeError ? true : undefined}
                    className="flex-1 px-3 py-2 border border-input rounded-lg text-sm bg-background text-foreground"
                  />
                  <Button onClick={handleAddInternalIPRange} size="small" aria-label="Add this internal range">
                    <Plus className="w-4 h-4" />
                  </Button>
                </div>
                {rangeError && <p role="alert" className="mb-2 text-xs text-destructive">{rangeError}</p>}
                <div className="space-y-2 max-h-48 overflow-y-auto">
                  {settings.internalIPRanges.length === 0 ? (
                    <p className="text-sm text-muted-foreground text-center py-4">
                      No internal IP ranges defined
                    </p>
                  ) : (
                    settings.internalIPRanges.map((range) => (
                      <div
                        key={range}
                        className="flex items-center justify-between p-2 bg-warning-muted border border-warning/30 rounded-lg"
                      >
                        <span className="text-sm font-mono text-foreground">{range}</span>
                        <Button
                          onClick={() => handleRemoveInternalIPRange(range)}
                          aria-label={`Remove internal range ${range}`}
                          appearance="ghost"
                          size="small"
                          className="h-6 w-6 p-0"
                        >
                          <X className="w-4 h-4 text-destructive" />
                        </Button>
                      </div>
                    ))
                  )}
                </div>
              </div>
            </CardContent>
          </Card>

          {/* Proxy & Real IP Settings */}
          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2">
                <Globe className="w-5 h-5 text-primary" />
                Proxy & Real IP Detection
              </CardTitle>
              <CardDescription>
                Configure how to extract the real client IP from proxy headers
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              <div className="space-y-3">
                <label className="flex items-center justify-between p-3 bg-muted rounded-lg cursor-pointer hover:bg-accent">
                  <div>
                    <div className="text-sm font-medium text-foreground">
                      Replace Client IP with Real IP
                    </div>
                    <div className="text-xs text-muted-foreground">Update ClientAddr/ClientHost with detected Real IP</div>
                  </div>
                  <input
                    type="checkbox"
                    checked={settings.proxySettings.replaceClientIP}
                    onChange={(e: ChangeEvent<HTMLInputElement>) => {
                      updateSettings({
                        proxySettings: {
                          ...settings.proxySettings,
                          replaceClientIP: e.target.checked,
                        },
                      });
                      showSavedIndicator();
                    }}
                    className="w-4 h-4"
                  />
                </label>

                <label className="flex items-center justify-between p-3 bg-muted rounded-lg cursor-pointer hover:bg-accent">
                  <div>
                    <div className="text-sm font-medium text-foreground">
                      Cloudflare Headers
                    </div>
                    <div className="text-xs text-muted-foreground">CF-Connecting-IP</div>
                  </div>
                  <input
                    type="checkbox"
                    checked={settings.proxySettings.enableCFHeaders}
                    onChange={(e: ChangeEvent<HTMLInputElement>) => {
                      updateSettings({
                        proxySettings: {
                          ...settings.proxySettings,
                          enableCFHeaders: e.target.checked,
                        },
                      });
                      showSavedIndicator();
                    }}
                    className="w-4 h-4"
                  />
                </label>

                <label className="flex items-center justify-between p-3 bg-muted rounded-lg cursor-pointer hover:bg-accent">
                  <div>
                    <div className="text-sm font-medium text-foreground">
                      X-Forwarded-For
                    </div>
                    <div className="text-xs text-muted-foreground">Standard proxy header</div>
                  </div>
                  <input
                    type="checkbox"
                    checked={settings.proxySettings.enableXForwardedFor}
                    onChange={(e: ChangeEvent<HTMLInputElement>) => {
                      updateSettings({
                        proxySettings: {
                          ...settings.proxySettings,
                          enableXForwardedFor: e.target.checked,
                        },
                      });
                      showSavedIndicator();
                    }}
                    className="w-4 h-4"
                  />
                </label>

                <label className="flex items-center justify-between p-3 bg-muted rounded-lg cursor-pointer hover:bg-accent">
                  <div>
                    <div className="text-sm font-medium text-foreground">
                      X-Real-IP
                    </div>
                    <div className="text-xs text-muted-foreground">Nginx proxy header</div>
                  </div>
                  <input
                    type="checkbox"
                    checked={settings.proxySettings.enableXRealIP}
                    onChange={(e: ChangeEvent<HTMLInputElement>) => {
                      updateSettings({
                        proxySettings: {
                          ...settings.proxySettings,
                          enableXRealIP: e.target.checked,
                        },
                      });
                      showSavedIndicator();
                    }}
                    className="w-4 h-4"
                  />
                </label>
              </div>

              {/* Custom Headers */}
              <div>
                <label className="block text-sm font-medium text-foreground mb-2">
                  Custom Proxy Headers ({settings.proxySettings.customHeaders.length})
                </label>
                <div className="flex gap-2 mb-3">
                  <input
                    type="text"
                    value={newCustomHeader}
                    onChange={(e: ChangeEvent<HTMLInputElement>) => setNewCustomHeader(e.target.value)}
                    onKeyPress={(e: React.KeyboardEvent<HTMLInputElement>) => e.key === 'Enter' && handleAddCustomHeader()}
                    placeholder="Header name (e.g., X-Custom-IP)"
                    className="flex-1 px-3 py-2 border border-input rounded-lg text-sm bg-background text-foreground"
                  />
                  <Button onClick={handleAddCustomHeader} size="small">
                    <Plus className="w-4 h-4" />
                  </Button>
                </div>
                <div className="space-y-2 max-h-32 overflow-y-auto">
                  {settings.proxySettings.customHeaders.map((header) => (
                    <div
                      key={header}
                      className="flex items-center justify-between p-2 bg-info-muted border border-info/30 rounded-lg"
                    >
                      <span className="text-sm font-mono text-foreground">{header}</span>
                      <Button
                        onClick={() => handleRemoveCustomHeader(header)}
                        appearance="ghost"
                        size="small"
                        className="h-6 w-6 p-0"
                      >
                        <X className="w-4 h-4 text-destructive" />
                      </Button>
                    </div>
                  ))}
                </div>
              </div>
            </CardContent>
          </Card>

          {/* Status Code Filtering */}
          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2">
                <Activity className="w-5 h-5 text-primary" />
                Status Code Filtering
              </CardTitle>
              <CardDescription>
                Exclude specific HTTP status codes from appearing in the dashboard
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              <div className="flex gap-2 mb-3">
                <input
                  type="number"
                  value={newStatusCode}
                  onChange={(e: ChangeEvent<HTMLInputElement>) => setNewStatusCode(e.target.value)}
                  onKeyPress={(e: React.KeyboardEvent<HTMLInputElement>) => e.key === 'Enter' && handleAddStatusCode()}
                  placeholder="Status code (e.g., 404)"
                  min="100"
                  max="599"
                  className="flex-1 px-3 py-2 border border-input rounded-lg text-sm bg-background text-foreground"
                />
                <Button onClick={handleAddStatusCode} size="small">
                  <Plus className="w-4 h-4" />
                </Button>
              </div>
              <div className="space-y-2 max-h-48 overflow-y-auto">
                {settings.excludeStatusCodes.length === 0 ? (
                  <p className="text-sm text-muted-foreground text-center py-4">
                    No status codes excluded
                  </p>
                ) : (
                  settings.excludeStatusCodes.map((code) => (
                    <div
                      key={code}
                      className="flex items-center justify-between p-2 bg-destructive-muted border border-destructive/30 rounded-lg"
                    >
                      <span className="text-sm font-mono text-foreground">{code}</span>
                      <Button
                        onClick={() => handleRemoveStatusCode(code)}
                        appearance="ghost"
                        size="small"
                        className="h-6 w-6 p-0"
                      >
                        <X className="w-4 h-4 text-destructive" />
                      </Button>
                    </div>
                  ))
                )}
              </div>
            </CardContent>
          </Card>

          {/* Bot & Path Filtering */}
          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2">
                <AlertTriangle className="w-5 h-5 text-primary" />
                Bot & Path Filtering
              </CardTitle>
              <CardDescription>
                Filter out bots and specific request paths
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-4">
              <label className="flex items-center justify-between p-3 bg-muted rounded-lg cursor-pointer hover:bg-accent">
                <div>
                  <div className="text-sm font-medium text-foreground">
                    Exclude Bots & Crawlers
                  </div>
                  <div className="text-xs text-muted-foreground">
                    Filters common bot user agents
                  </div>
                </div>
                <input
                  type="checkbox"
                  checked={settings.excludeBots}
                  onChange={(e: ChangeEvent<HTMLInputElement>) => {
                    updateSettings({ excludeBots: e.target.checked });
                    showSavedIndicator();
                  }}
                  className="w-4 h-4"
                />
              </label>

              <div>
                <label className="block text-sm font-medium text-foreground mb-2">
                  Excluded Paths ({settings.excludePaths.length})
                </label>
                <div className="flex gap-2 mb-3">
                  <input
                    type="text"
                    value={newPath}
                    onChange={(e: ChangeEvent<HTMLInputElement>) => setNewPath(e.target.value)}
                    onKeyPress={(e: React.KeyboardEvent<HTMLInputElement>) => e.key === 'Enter' && handleAddPath()}
                    placeholder="Path to exclude (e.g., /health)"
                    className="flex-1 px-3 py-2 border border-input rounded-lg text-sm bg-background text-foreground"
                  />
                  <Button onClick={handleAddPath} size="small">
                    <Plus className="w-4 h-4" />
                  </Button>
                </div>
                <div className="space-y-2 max-h-48 overflow-y-auto">
                  {settings.excludePaths.length === 0 ? (
                    <p className="text-sm text-muted-foreground text-center py-4">
                      No paths excluded
                    </p>
                  ) : (
                    settings.excludePaths.map((path) => (
                      <div
                        key={path}
                        className="flex items-center justify-between p-2 bg-destructive-muted border border-destructive/30 rounded-lg"
                      >
                        <span className="text-sm font-mono text-foreground">{path}</span>
                        <Button
                          onClick={() => handleRemovePath(path)}
                          appearance="ghost"
                          size="small"
                          className="h-6 w-6 p-0"
                        >
                          <X className="w-4 h-4 text-destructive" />
                        </Button>
                      </div>
                    ))
                  )}
                </div>
              </div>
            </CardContent>
          </Card>

          {/* Hidden services (#60) */}
          <Card className="lg:col-span-2">
            <CardHeader>
              <CardTitle className="flex items-center gap-2">
                <EyeOff className="w-5 h-5 text-primary" />
                Hidden Services
              </CardTitle>
              <CardDescription>
                Requests to these services are left out of the Clients, Geography and Logs sections, such as a health checker
                you already know about.
              </CardDescription>
            </CardHeader>
            <CardContent className="space-y-3">
              <div className="flex gap-2">
                <input
                  type="text"
                  value={newHiddenService}
                  onChange={(e: ChangeEvent<HTMLInputElement>) => setNewHiddenService(e.target.value)}
                  onKeyDown={(e: React.KeyboardEvent<HTMLInputElement>) => e.key === 'Enter' && handleAddHiddenService()}
                  placeholder="Service name, such as uptime-probe@docker"
                  aria-label="Service to hide"
                  className="flex-1 px-3 py-2 border border-input rounded-lg text-sm bg-background text-foreground"
                />
                <Button onClick={handleAddHiddenService} size="small" aria-label="Hide this service">
                  <Plus className="w-4 h-4" />
                </Button>
              </div>
              {settings.hiddenServices.length === 0 ? (
                <p className="text-sm text-muted-foreground">No services hidden</p>
              ) : (
                <ul className="flex flex-wrap gap-2" aria-label="Hidden services">
                  {settings.hiddenServices.map((service) => (
                    <li key={service} className="flex items-center gap-1 rounded-lg border border-border px-2 py-1">
                      <span className="text-sm font-mono text-foreground">{service}</span>
                      <Button
                        onClick={() => {
                          updateSettings({ hiddenServices: settings.hiddenServices.filter((s) => s !== service) });
                          showSavedIndicator();
                        }}
                        appearance="ghost"
                        size="small"
                        className="h-6 w-6 p-0"
                        aria-label={`Show service ${service} again`}
                      >
                        <X className="w-4 h-4 text-destructive" />
                      </Button>
                    </li>
                  ))}
                </ul>
              )}
            </CardContent>
          </Card>

          {/* Saved filters */}
          <Card className="lg:col-span-2">
            <CardHeader>
              <CardTitle className="flex items-center gap-2">
                <Bookmark className="w-5 h-5 text-primary" />
                Saved Filters
              </CardTitle>
              <CardDescription>
                Named sets of filter conditions and hidden services. They are kept for your account in this browser; the default
                set applies when you sign in.
              </CardDescription>
            </CardHeader>
            <CardContent>
              <SavedFilterMenu
                userId={user?.id}
                current={{ customConditions: settings.customConditions, hiddenServices: settings.hiddenServices }}
                onApply={(content) => {
                  updateSettings(content);
                  showSavedIndicator();
                }}
              />
            </CardContent>
          </Card>

          {/* Custom Conditions */}
          <Card className="lg:col-span-2">
            <CardHeader>
              <div className="flex items-center justify-between">
                <div>
                  <CardTitle className="flex items-center gap-2">
                    <Filter className="w-5 h-5 text-primary" />
                    Filter Conditions
                  </CardTitle>
                  <CardDescription>
                    Hide matching requests, or show only them: by address or range (IPv4 or IPv6), status code or class,
                    response time, service, router, path, user agent, country, or requests with no router or service.
                  </CardDescription>
                </div>
                <Button
                  onClick={() => {
                    setEditingId(null);
                    setShowCustomConditionForm(!showCustomConditionForm);
                  }}
                  size="small"
                  aria-expanded={showCustomConditionForm}
                >
                  <Plus className="w-4 h-4 mr-2" />
                  New filter
                </Button>
              </div>
            </CardHeader>
            <CardContent>
              {showCustomConditionForm && (
                <div className="mb-6 p-4 bg-muted rounded-lg border border-border">
                  <FilterBuilder
                    key={editingId ?? 'new'}
                    existing={settings.customConditions}
                    editing={editingCondition}
                    onSubmit={handleSubmitCondition}
                    onCancel={() => {
                      setEditingId(null);
                      setShowCustomConditionForm(false);
                    }}
                  />
                </div>
              )}

              {/* Custom Conditions List */}
              <div className="space-y-3">
                {settings.customConditions.length === 0 ? (
                  <p className="text-sm text-muted-foreground text-center py-8">
                    No filter conditions defined
                  </p>
                ) : (
                  settings.customConditions.map((condition) => (
                    <div
                      key={condition.id}
                      className="p-4 bg-card border border-border rounded-lg"
                    >
                      <div className="flex items-start justify-between">
                        <div className="flex-1">
                          <div className="flex items-center gap-2 mb-2">
                            <h4 className="text-sm font-semibold text-foreground">
                              {condition.name}
                            </h4>
                            <Badge color={condition.enabled ? 'green' : 'neutral'}>
                              {condition.enabled ? 'Active' : 'Disabled'}
                            </Badge>
                            <Badge color={condition.mode === 'include' ? 'blue' : 'red'}>
                              {condition.mode === 'include' ? 'INCLUDE' : 'EXCLUDE'}
                            </Badge>
                          </div>
                          <p className="text-xs text-muted-foreground font-mono">{describeCondition(condition)}</p>
                          {condition.description && (
                            <p className="text-xs text-muted-foreground mt-1">
                              {condition.description}
                            </p>
                          )}
                        </div>
                        <div className="flex items-center gap-2">
                          <Button
                            onClick={() => {
                              setEditingId(condition.id);
                              setShowCustomConditionForm(true);
                            }}
                            appearance="ghost"
                            size="small"
                            className="h-8 w-8 p-0"
                            aria-label={`Edit ${condition.name}`}
                          >
                            <Edit2 className="w-4 h-4 text-muted-foreground" />
                          </Button>
                          <label className="cursor-pointer">
                            <input
                              type="checkbox"
                              checked={condition.enabled}
                              onChange={(e: ChangeEvent<HTMLInputElement>) => {
                                updateCustomCondition(condition.id, {
                                  enabled: e.target.checked,
                                });
                                showSavedIndicator();
                              }}
                              className="w-4 h-4"
                              aria-label={`${condition.name} on`}
                            />
                          </label>
                          <Button
                            aria-label={`Delete ${condition.name}`}
                            onClick={() => {
                              removeCustomCondition(condition.id);
                              showSavedIndicator();
                            }}
                            appearance="ghost"
                            size="small"
                            className="h-8 w-8 p-0"
                          >
                            <Trash2 className="w-4 h-4 text-destructive" />
                          </Button>
                        </div>
                      </div>
                    </div>
                  ))
                )}
              </div>
            </CardContent>
          </Card>
        </div>

        {/* Info Card */}
        <Card className="mt-6">
          <CardContent className="py-6">
            <div className="flex items-start gap-3">
              <AlertTriangle className="w-5 h-5 text-info flex-shrink-0 mt-0.5" />
              <div>
                <h4 className="font-semibold text-foreground mb-1">
                  How Filters Work
                </h4>
                <ul className="text-sm text-muted-foreground space-y-1">
                  <li>• Filters apply in this browser to the records it holds: the Clients, Geography and Logs sections. Overview and Traffic show the server&apos;s totals for the range.</li>
                  <li>• Filters are saved automatically in this browser and cleared at sign-out; save a set under Saved Filters to keep it for your next sign-in.</li>
                  <li>• &quot;Hide internal traffic&quot; hides the dashboard&apos;s and agent&apos;s own requests (paths and services set by the server) and the internal ranges listed here.</li>
                  <li>• Proxy headers are checked in order of priority: CF-Connecting-IP → X-Real-IP → X-Forwarded-For → Custom Headers</li>
                  <li>• Custom conditions support regex patterns for advanced filtering</li>
                  <li>• Bot detection uses common user agent patterns (GoogleBot, BingBot, etc.)</li>
                </ul>
              </div>
            </div>
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
