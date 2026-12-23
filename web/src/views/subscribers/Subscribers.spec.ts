import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'

// CSV export for subscribers (GAP-27): the Export CSV affordance carries the
// list's current search and status filters into the streamed CSV endpoint and
// opens it as a plain download. It is a workspace-scoped read — offered to
// every member, not only editors (the audit log export's posture).
const subscribersApi = vi.hoisted(() => ({
  list: vi.fn(),
  get: vi.fn(),
  create: vi.fn(),
  update: vi.fn(),
  delete: vi.fn(),
  bulkImportJSON: vi.fn(),
  bulkImportCSV: vi.fn(),
}))
vi.mock('../../api/subscribers', () => ({ subscribersApi }))

// The import dialogs load target lists lazily — never on a plain mount.
const subscriberListsApi = vi.hoisted(() => ({ list: vi.fn() }))
vi.mock('../../api/subscriberLists', () => ({ subscriberListsApi }))

const exportsApi = vi.hoisted(() => ({
  getSubscribersExportUrl: vi.fn(),
  getSubscriberListExportUrl: vi.fn(),
  getSegmentExportUrl: vi.fn(),
  getMessagesExportUrl: vi.fn(),
}))
vi.mock('../../api/exports', () => ({ exportsApi }))

const notify = vi.hoisted(() => ({ error: vi.fn(), success: vi.fn() }))
vi.mock('../../stores/notification', () => ({ useNotificationStore: () => notify }))

// The editor affordances (Import JSON/CSV, Add Subscriber) gate on the
// workspace role; the export must not.
const wsState = vi.hoisted(() => ({ canEdit: true }))
vi.mock('../../stores/workspace', () => ({ useWorkspaceStore: () => ({ canEdit: wsState.canEdit }) }))

vi.mock('vue-router', () => ({
  useRoute: () => ({ params: {}, query: {} }),
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
}))

import Subscribers from './Subscribers.vue'

// Factory, not a shared object: the row shape the list page renders.
function subscriberRow() {
  return {
    id: 1,
    user_id: 1,
    workspace_id: 3,
    email: 'jane@example.test',
    name: 'Jane Doe',
    status: 'subscribed',
    custom_fields: { plan: 'pro' },
    timezone: '',
    language: '',
    subscribed_at: null,
    unsubscribed_at: null,
    created_at: '2026-01-01T00:00:00Z',
  }
}

function paginated(data: unknown[]) {
  return {
    data: {
      success: true,
      data,
      pageable: { current_page: 0, size: 20, total_pages: 1, total_elements: data.length, empty: data.length === 0 },
    },
  }
}

// Mounted wrappers are tracked and unmounted after each test — leftover
// instances in the shared happy-dom document pollute later mounts.
const mounted: VueWrapper[] = []
let windowOpen: ReturnType<typeof vi.spyOn>

async function mountView() {
  const wrapper = mount(Subscribers, {
    global: { stubs: { Pagination: true } },
  })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  vi.clearAllMocks()
  wsState.canEdit = true
  subscribersApi.list.mockResolvedValue(paginated([subscriberRow()]))
  subscriberListsApi.list.mockResolvedValue(paginated([]))
  exportsApi.getSubscribersExportUrl.mockReturnValue('/api/v1/workspaces/current/subscribers/export?search=Jane')
  windowOpen = vi.spyOn(window, 'open').mockReturnValue(null)
})

afterEach(() => {
  while (mounted.length) mounted.pop()!.unmount()
  windowOpen.mockRestore()
})

describe('Subscribers CSV export', () => {
  it('offers Export CSV to non-editing members too, next to the editor-only affordances', async () => {
    wsState.canEdit = false
    const wrapper = await mountView()

    expect(wrapper.findAll('button').some((b) => b.text() === 'Export CSV')).toBe(true)
    // Import and create remain editor-gated.
    expect(wrapper.findAll('button').some((b) => b.text() === 'Import JSON')).toBe(false)
    expect(wrapper.findAll('button').some((b) => b.text() === 'Add Subscriber')).toBe(false)
  })

  it('opens the export endpoint with the active list filters', async () => {
    const wrapper = await mountView()

    await wrapper.find('input.form-input').setValue('Jane')
    await wrapper.find('select.form-select').setValue('subscribed')
    await wrapper.findAll('button').find((b) => b.text() === 'Export CSV')!.trigger('click')
    await flushPromises()

    expect(exportsApi.getSubscribersExportUrl).toHaveBeenCalledWith({ search: 'Jane', status: 'subscribed' })
    expect(windowOpen).toHaveBeenCalledWith('/api/v1/workspaces/current/subscribers/export?search=Jane', '_blank')
  })

  it('exports the unfiltered list when no filter is set', async () => {
    exportsApi.getSubscribersExportUrl.mockReturnValue('/api/v1/workspaces/current/subscribers/export')
    const wrapper = await mountView()

    await wrapper.findAll('button').find((b) => b.text() === 'Export CSV')!.trigger('click')
    await flushPromises()

    expect(exportsApi.getSubscribersExportUrl).toHaveBeenCalledWith({ search: undefined, status: undefined })
    expect(windowOpen).toHaveBeenCalledWith('/api/v1/workspaces/current/subscribers/export', '_blank')
  })
})
