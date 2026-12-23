import api from './client'
import type { ApiResponse, PaginatedResponse, Subscriber, BulkImportResult, SubscriberStatus } from './types'

export const subscribersApi = {
  list(page = 0, size = 20, search = '', status?: SubscriberStatus) {
    return api.get<PaginatedResponse<Subscriber>>('/workspaces/current/subscribers', {
      params: { page, size, search: search || undefined, status: status || undefined },
    })
  },
  get(id: number) {
    return api.get<ApiResponse<Subscriber>>(`/workspaces/current/subscribers/${id}`)
  },
  create(data: { email: string; name: string; custom_fields?: Record<string, any> }) {
    return api.post<ApiResponse<Subscriber>>('/workspaces/current/subscribers', data)
  },
  update(id: number, data: { email?: string; name?: string; status?: SubscriberStatus; custom_fields?: Record<string, any> }) {
    return api.put<ApiResponse<Subscriber>>(`/workspaces/current/subscribers/${id}`, data)
  },
  delete(id: number) {
    return api.delete(`/workspaces/current/subscribers/${id}`)
  },
  bulkImportJSON(subscribers: { email: string; name?: string; custom_fields?: Record<string, any> }[], listId?: number) {
    return api.post<ApiResponse<BulkImportResult>>('/workspaces/current/subscribers/import/json', {
      subscribers,
      // Double opt-in (RF-F075): optionally target a list; the backend honors
      // the list's double opt-in policy.
      list_id: listId,
    })
  },
  bulkImportCSV(file: File, columnMapping?: Record<string, string>, listId?: number) {
    const formData = new FormData()
    formData.append('file', file)
    if (columnMapping) {
      formData.append('column_mapping', JSON.stringify(columnMapping))
    }
    // Double opt-in (RF-F075): optionally target a list; the backend honors
    // the list's double opt-in policy.
    if (listId !== undefined) {
      formData.append('list_id', String(listId))
    }
    return api.post<ApiResponse<BulkImportResult>>('/workspaces/current/subscribers/import/csv', formData, {
      headers: { 'Content-Type': 'multipart/form-data' },
    })
  },

  // ---- Subscriber tags (RF-F076 / GAP-29 / CON-006) ----

  // The workspace's tags ordered by name with member counts — the
  // autocompletion-friendly listing (labels are unique per workspace).
  listTags(page = 0, size = 200, search = '') {
    return api.get<PaginatedResponse<SubscriberTagUsage>>('/workspaces/current/tags', {
      params: { page, size, search: search || undefined },
    })
  },
  createTag(name: string, color = '') {
    return api.post<ApiResponse<SubscriberTag>>('/workspaces/current/tags', { name, color })
  },
  updateTag(id: number, data: { name?: string; color?: string }) {
    return api.put<ApiResponse<SubscriberTag>>(`/workspaces/current/tags/${id}`, data)
  },
  deleteTag(id: number) {
    return api.delete(`/workspaces/current/tags/${id}`)
  },
  // The tags attached to one subscriber.
  subscriberTags(subscriberId: number) {
    return api.get<ApiResponse<SubscriberTag[]>>(`/workspaces/current/subscribers/${subscriberId}/tags`)
  },
  // Attaches every named tag (unknown labels are created on the fly) and
  // resolves to the subscriber's full tag set.
  assignSubscriberTags(subscriberId: number, tags: string[]) {
    return api.post<ApiResponse<SubscriberTag[]>>(`/workspaces/current/subscribers/${subscriberId}/tags`, { tags })
  },
  removeSubscriberTag(subscriberId: number, tagId: number) {
    return api.delete(`/workspaces/current/subscribers/${subscriberId}/tags/${tagId}`)
  },
  // Subscribers carrying a tag — the tag-filtered contact listing.
  listByTag(tagId: number, page = 0, size = 20) {
    return api.get<PaginatedResponse<Subscriber>>(`/workspaces/current/tags/${tagId}/subscribers`, {
      params: { page, size },
    })
  },

  // ---- Contact activity timeline + unsubscribe reasons (GAP-32) ----

  // One subscriber's message timeline, paginated newest first. Each row is a
  // lifecycle event of one message the contact received; email_uuid is the
  // message reference (dashboard route /emails/{uuid}).
  activity(id: number, page = 0, size = 20) {
    return api.get<PaginatedResponse<SubscriberActivityItem>>(`/workspaces/current/subscribers/${id}/activity`, {
      params: { page, size },
    })
  },
  // Unsubscribe-reason histogram: workspace-wide, or per list with listId.
  // reason '' means no reason was captured (rendered as "Unspecified").
  unsubscribeReasons(listId?: number) {
    return api.get<ApiResponse<UnsubscribeReasonReport>>('/workspaces/current/subscribers/unsubscribe-reasons', {
      params: { list_id: listId },
    })
  },
}

// One timeline row of the per-subscriber activity read model (GAP-32).
// Defined here — the subscribers domain's API module — not in types.ts.
export interface SubscriberActivityItem {
  // sent | delivered | failed | forwarded | composed | opened | clicked | bounced | complained | unsubscribed
  type: string
  occurred_at: string
  // The message the event belongs to; the dashboard links to /emails/{uuid}.
  email_uuid: string
  campaign_id?: number | null
  campaign_name?: string
  // Clicked destination (click events).
  url?: string
  // Bounce / failure error text.
  detail?: string
}

export interface UnsubscribeReasonCount {
  // '' = no reason captured.
  reason: string
  count: number
}

export interface UnsubscribeListReasonCount {
  list_id: number
  list_name: string
  reason: string
  count: number
}

export interface UnsubscribeReasonReport {
  reasons: UnsubscribeReasonCount[]
  // Per-(list, reason) breakdown; only present on the workspace-level report.
  by_list: UnsubscribeListReasonCount[]
}

// A tag of the workspace taxonomy; labels are unique per workspace and
// stored normalized (trimmed, lowercase). Defined here — the subscribers
// domain's API module — not in types.ts.
export interface SubscriberTag {
  id: number
  name: string
  color: string
  created_at: string
  updated_at: string | null
}

// A row of the workspace tag listing: the tag plus how many subscribers
// carry it.
export interface SubscriberTagUsage extends SubscriberTag {
  subscriber_count: number
}
