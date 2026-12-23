import api from './client'

// GAP-27 CSV exports: URL builders for the streamed CSV endpoints. Kept in
// their own module (not the domain api files) because these are plain GET
// downloads — the session cookie travels with the navigation and the server
// streams text/csv as a download, so there is no axios call to type. The
// workspace scoping rides the same header/parameter middleware as every other
// dashboard call; the audit export's URL builder (logs.ts) is the precedent.

const BASE = '/workspaces/current'

/**
 * Query-string builder shared by the export URLs. Undefined and empty values
 * are dropped so a cleared filter exports the unfiltered list; array values
 * become repeatable params (the message history's status filter is ANY-of).
 */
function buildQuery(params: object): string {
  const q = new URLSearchParams()
  const entries = Object.entries(
    params as Record<string, string | number | (string | number)[] | undefined>,
  )
  for (const [key, value] of entries) {
    if (value === undefined || value === '') continue
    if (Array.isArray(value)) {
      for (const v of value) q.append(key, String(v))
    } else {
      q.append(key, String(value))
    }
  }
  return q.toString()
}

export interface SubscriberExportParams {
  /** The subscriber list's search filter (email or name substring). */
  search?: string
  /** The subscriber list's status filter (subscribed, unsubscribed, …). */
  status?: string
}

export interface MessageExportParams {
  /** Repeatable and non-exclusive, exactly like the message-history list's. */
  status?: string[]
  /** Only 'email' exists; the platform sends email exclusively (validated, not filterable). */
  channel?: string
  contact?: string
  message_id?: string
  external_id?: string
  list_id?: string | number
  template_id?: string
  block_id?: string | number
  broadcast_id?: string | number
  /** created_at window lower bound (RFC3339 or YYYY-MM-DD). */
  from?: string
  /** created_at window upper bound (RFC3339 or YYYY-MM-DD; a date includes its day). */
  to?: string
}

export const exportsApi = {
  /**
   * CSV export URL for the workspace's subscribers — the same search and
   * status filters as the subscribers list.
   */
  getSubscribersExportUrl(params: SubscriberExportParams = {}) {
    const base = (api.defaults.baseURL as string | undefined) || '/api/v1'
    return `${base}${BASE}/subscribers/export?${buildQuery(params)}`
  },

  /**
   * CSV export URL for one subscriber list's member rows.
   */
  getSubscriberListExportUrl(listId: number) {
    const base = (api.defaults.baseURL as string | undefined) || '/api/v1'
    return `${base}${BASE}/subscriber-lists/${listId}/export`
  },

  /**
   * CSV export URL for one saved segment's member rows (the segment condition
   * is resolved server-side, so the export matches the segment preview).
   */
  getSegmentExportUrl(segmentId: number) {
    const base = (api.defaults.baseURL as string | undefined) || '/api/v1'
    return `${base}${BASE}/segments/${segmentId}/export`
  },

  /**
   * CSV export URL for the workspace message history — the same filters as
   * the message-history list (status, contact, ids), plus a from/to window.
   */
  getMessagesExportUrl(params: MessageExportParams = {}) {
    const base = (api.defaults.baseURL as string | undefined) || '/api/v1'
    return `${base}${BASE}/logs/messages/export?${buildQuery(params)}`
  },
}
