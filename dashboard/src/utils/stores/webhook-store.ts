// Notification destinations (Discord, Slack, Telegram and generic webhooks)
// on the v1 API. This replaces the localStorage store.
//
// Webhook URLs and bot tokens are write-only: they leave the browser in a
// create or change and are never kept here. What the list shows comes from
// the server: secretSet and a redacted target. An optimistic change applies
// only the name, the enabled flag and the Telegram chat ID.
import { alertApiClient, type AlertApi } from '../alert-api-client';
import type { DeliveryTestResult, Destination, DestinationCreate, DestinationUpdate } from '../types/alerting';
import { createCollectionStore } from './collection-store';

export function applyDestinationUpdate(d: Destination, patch: DestinationUpdate): Destination {
  const next: Destination = { ...d };
  if (patch.name !== undefined) next.name = patch.name;
  if (patch.enabled !== undefined) next.enabled = patch.enabled;
  if (patch.chatId !== undefined) next.chatId = patch.chatId;
  return next;
}

export function createWebhookStore(alertApi: AlertApi = alertApiClient) {
  const base = createCollectionStore<Destination>(() => alertApi.listDestinations());
  const update = (id: string, patch: DestinationUpdate): Promise<Destination> =>
    base.update(id, (d) => applyDestinationUpdate(d, patch), () => alertApi.updateDestination(id, patch));
  return {
    subscribe: base.subscribe,
    getSnapshot: base.getSnapshot,
    load: base.load,

    async create(input: DestinationCreate): Promise<Destination> {
      const destination = await alertApi.createDestination(input);
      base.insert(destination);
      return destination;
    },

    update,

    setEnabled: (id: string, enabled: boolean): Promise<Destination> => update(id, { enabled }),

    remove: (id: string): Promise<void> => base.remove(id, () => alertApi.deleteDestination(id)),

    /** The server sends a test message with the stored settings. */
    test: (id: string): Promise<DeliveryTestResult> => alertApi.testDestination(id),

    /** The server sends a test message to settings not saved yet. */
    testDraft: (input: DestinationCreate): Promise<DeliveryTestResult> => alertApi.testDraft(input),
  };
}

export type WebhookStore = ReturnType<typeof createWebhookStore>;
