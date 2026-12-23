// Copyright (c) 2026 Jonas Kaninda.
//
// This file is part of Posta.
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.
//
// SPDX-License-Identifier: AGPL-3.0-or-later

import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'

// The custom tracking domain surface (RF-F029): the settings tab must show the
// configured hostname with its verification state and TXT record, route the
// Verify action through verify_tracking_domain on the settings endpoint, and
// include the hostname when the settings are saved.
const settingsApi = vi.hoisted(() => ({
  getWorkspaceSettings: vi.fn(),
  updateWorkspaceSettings: vi.fn(),
}))
vi.mock('../../api/settings', () => ({ settingsApi }))

const workspaceApi = vi.hoisted(() => ({
  getCurrent: vi.fn(),
  getPlan: vi.fn(),
  update: vi.fn(),
  delete: vi.fn(),
  exportData: vi.fn(),
  importData: vi.fn(),
  deleteContacts: vi.fn(),
  deleteEmailLogs: vi.fn(),
  deleteMessages: vi.fn(),
}))
vi.mock('../../api/workspaces', () => ({ workspaceApi }))

const oauthApi = vi.hoisted(() => ({
  getSSO: vi.fn(),
  providers: vi.fn(),
  setSSO: vi.fn(),
  deleteSSO: vi.fn(),
}))
vi.mock('../../api/oauth', () => ({ oauthApi }))

const notify = vi.hoisted(() => ({ error: vi.fn(), success: vi.fn() }))
vi.mock('../../stores/notification', () => ({ useNotificationStore: () => notify }))

vi.mock('../../stores/workspace', () => ({
  useWorkspaceStore: () => ({
    currentWorkspaceId: 5,
    workspaces: [{ id: 5, name: 'Acme', role: 'owner' }],
    ownWorkspaces: [{ id: 5 }],
    setWorkspace: vi.fn(),
    fetchWorkspaces: vi.fn(),
  }),
}))

vi.mock('../../composables/useConfirm', () => ({
  useConfirm: () => ({ confirm: vi.fn().mockResolvedValue(false) }),
}))

vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { id: '5' }, query: {} }),
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
}))

import WorkspaceSettingsView from './WorkspaceSettings.vue'
import type { WorkspaceSettings } from '../../api/types'

function settingsFixture(overrides: Record<string, unknown> = {}): WorkspaceSettings & Record<string, unknown> {
  return {
    id: 3,
    workspace_id: 5,
    timezone: 'UTC',
    default_sender_name: '',
    default_sender_email: '',
    webhook_retry_count: 3,
    api_key_expiry_days: 90,
    bounce_auto_suppress: true,
    require_verified_domain: false,
    tracking_domain: '',
    tracking_domain_token: '',
    tracking_domain_verified: false,
    tracking_domain_verified_at: null,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

function apiOk<T>(data: T) {
  return Promise.resolve({ data: { success: true, data } })
}

beforeEach(() => {
  vi.clearAllMocks()
  workspaceApi.getCurrent.mockResolvedValue(
    apiOk({ id: 5, name: 'Acme', slug: 'acme', description: '', system: false })
  )
  workspaceApi.getPlan.mockResolvedValue(apiOk(null))
})

function findSection(wrapper: ReturnType<typeof mount>, heading: string) {
  return wrapper.findAll('h4').find((h) => h.text().includes(heading))?.element
    .closest('.card-body') as HTMLElement | undefined
}

it('shows the tracking hostname with its pending state and TXT record before verification', async () => {
  settingsApi.getWorkspaceSettings.mockResolvedValue(
    apiOk(settingsFixture({ tracking_domain: 'track.brand.example', tracking_domain_token: 'tok123' }))
  )
  const wrapper = mount(WorkspaceSettingsView)
  await flushPromises()

  const section = findSection(wrapper, 'Custom Tracking Domain')
  expect(section).toBeDefined()
  const input = section!.querySelector('input.form-input')!
  expect((input as HTMLInputElement).value).toBe('track.brand.example')

  const text = section!.textContent!
  expect(text).toContain('Pending verification')
  expect(text).toContain('posta-tracking=tok123')
  expect(text).toContain('Verify')
})

it('shows the verified badge without the TXT record once verification succeeded', async () => {
  settingsApi.getWorkspaceSettings.mockResolvedValue(
    apiOk(
      settingsFixture({
        tracking_domain: 'track.brand.example',
        tracking_domain_token: 'tok123',
        tracking_domain_verified: true,
        tracking_domain_verified_at: '2026-12-01T00:00:00Z',
      })
    )
  )
  const wrapper = mount(WorkspaceSettingsView)
  await flushPromises()

  const section = findSection(wrapper, 'Custom Tracking Domain')!
  const text = section.textContent!
  expect(text).toContain('Verified')
  expect(text).not.toContain('Pending verification')
  expect(text).not.toContain('posta-tracking=')
})

it('routes the Verify action through verify_tracking_domain and reflects the result', async () => {
  settingsApi.getWorkspaceSettings.mockResolvedValue(
    apiOk(settingsFixture({ tracking_domain: 'track.brand.example', tracking_domain_token: 'tok123' }))
  )
  settingsApi.updateWorkspaceSettings.mockResolvedValue(
    apiOk(settingsFixture({ tracking_domain: 'track.brand.example', tracking_domain_token: 'tok123', tracking_domain_verified: true }))
  )
  const wrapper = mount(WorkspaceSettingsView)
  await flushPromises()

  const section = findSection(wrapper, 'Custom Tracking Domain')!
  const verifyBtn = Array.from(section.querySelectorAll('button')).find((b) => b.textContent?.trim() === 'Verify')!
  await verifyBtn.click()
  await flushPromises()

  expect(settingsApi.updateWorkspaceSettings).toHaveBeenCalledTimes(1)
  expect(settingsApi.updateWorkspaceSettings).toHaveBeenCalledWith(
    expect.objectContaining({ verify_tracking_domain: true })
  )
  expect(notify.success).toHaveBeenCalledWith('Tracking domain verified')

  // The updated state (from the response) is rendered.
  const refreshed = findSection(wrapper, 'Custom Tracking Domain')!
  expect(refreshed.textContent).toContain('Verified')
})

it('reports a failed verification (TXT record not found yet)', async () => {
  settingsApi.getWorkspaceSettings.mockResolvedValue(
    apiOk(settingsFixture({ tracking_domain: 'track.brand.example', tracking_domain_token: 'tok123' }))
  )
  settingsApi.updateWorkspaceSettings.mockResolvedValue(
    apiOk(settingsFixture({ tracking_domain: 'track.brand.example', tracking_domain_token: 'tok123', tracking_domain_verified: false }))
  )
  const wrapper = mount(WorkspaceSettingsView)
  await flushPromises()

  const section = findSection(wrapper, 'Custom Tracking Domain')!
  const verifyBtn = Array.from(section.querySelectorAll('button')).find((b) => b.textContent?.trim() === 'Verify')!
  await verifyBtn.click()
  await flushPromises()

  expect(notify.error).toHaveBeenCalledWith('TXT record not found yet — check DNS propagation and retry')
})

it('saves the tracking hostname with the settings payload', async () => {
  settingsApi.getWorkspaceSettings.mockResolvedValue(
    apiOk(settingsFixture({ tracking_domain: 'track.brand.example', tracking_domain_token: 'tok123' }))
  )
  settingsApi.updateWorkspaceSettings.mockResolvedValue(apiOk(settingsFixture()))
  const wrapper = mount(WorkspaceSettingsView)
  await flushPromises()

  const section = findSection(wrapper, 'Custom Tracking Domain')!
  const saveBtn = Array.from(section.querySelectorAll('button')).find((b) => b.textContent?.trim() === 'Save')!
  await saveBtn.click()
  await flushPromises()

  expect(settingsApi.updateWorkspaceSettings).toHaveBeenCalledWith(
    expect.objectContaining({ tracking_domain: 'track.brand.example' })
  )
})
