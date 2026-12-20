import api from './client'
import type { ApiResponse, PaginatedResponse, SMTPCredential, SMTPCredentialCreateInput, SMTPCredentialCreateResponse } from './types'

export const smtpRelayApi = {
  list(page = 0, size = 20) {
    return api.get<PaginatedResponse<SMTPCredential>>('/workspaces/current/smtp-credentials', { params: { page, size } })
  },
  create(payload: SMTPCredentialCreateInput) {
    const body: Record<string, any> = { name: payload.name }
    if (payload.username) body.username = payload.username
    if (payload.allowed_ips && payload.allowed_ips.length > 0) body.allowed_ips = payload.allowed_ips
    if (payload.domain_scope) body.domain_scope = payload.domain_scope
    if (payload.connection_type) body.connection_type = payload.connection_type
    if (payload.domain) body.domain = payload.domain
    // Limited-scope allowlist, presence idiom like the other optionals: the
    // cleaned array goes out only when the scope is 'limited' and non-empty —
    // never for 'multiple', which the server treats as any verified domain.
    if (payload.domain_scope === 'limited' && payload.allowed_domains && payload.allowed_domains.length > 0) {
      body.allowed_domains = payload.allowed_domains
    }
    // Presence idiom like the other optionals: empty hostname means auto, so
    // omitting it is equivalent to sending it empty.
    if (payload.hostname) body.hostname = payload.hostname
    return api.post<ApiResponse<SMTPCredentialCreateResponse>>('/workspaces/current/smtp-credentials', body)
  },
  update(id: number, payload: { name: string; username: string; hostname?: string }) {
    // Pointer semantics for hostname: the key is sent whenever the caller
    // provides it, even as an empty string — empty = reset to auto. Omitted
    // key = hostname unchanged.
    const body: Record<string, any> = { name: payload.name, username: payload.username }
    if (payload.hostname !== undefined) body.hostname = payload.hostname
    return api.put<ApiResponse<SMTPCredential>>(`/workspaces/current/smtp-credentials/${id}`, body)
  },
  revoke(id: number) {
    return api.post(`/workspaces/current/smtp-credentials/${id}/revoke`)
  },
  delete(id: number) {
    return api.delete(`/workspaces/current/smtp-credentials/${id}`)
  },
}
