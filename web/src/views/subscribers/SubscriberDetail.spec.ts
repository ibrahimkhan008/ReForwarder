import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'

// Contact activity timeline + unsubscribe-reason breakdown on the subscriber
// detail page (GAP-32): the timeline renders newest first with a message
// link per row and a Load-more affordance while pages remain, and the reason
// panel surfaces the workspace histogram (empty reasons read as Unspecified).
const subscribersApi = vi.hoisted(() => ({
  get: vi.fn(),
  update: vi.fn(),
  delete: vi.fn(),
  subscriberTags: vi.fn(),
  listTags: vi.fn(),
  assignSubscriberTags: vi.fn(),
  removeSubscriberTag: vi.fn(),
  activity: vi.fn(),
  unsubscribeReasons: vi.fn(),
}))
vi.mock('../../api/subscribers', () => ({ subscribersApi }))

const notify = vi.hoisted(() => ({ error: vi.fn(), success: vi.fn() }))
vi.mock('../../stores/notification', () => ({ useNotificationStore: () => notify }))

const confirm = vi.hoisted(() => vi.fn())
vi.mock('../../composables/useConfirm', () => ({ useConfirm: () => ({ confirm }) }))

const wsStore = vi.hoisted(() => ({ canEdit: false }))
vi.mock('../../stores/workspace', () => ({ useWorkspaceStore: () => wsStore }))

vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { id: '5' }, query: {} }),
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
}))

import SubscriberDetail from './SubscriberDetail.vue'

// Factory, not a shared object: tests that mutate rows must not leak state
// into later mounts.
function subscriberRow() {
  return {
    id: 5,
    email: 'alice@test.local',
    name: 'Alice',
    status: 'subscribed',
    custom_fields: {},
    subscribed_at: '2026-01-01T00:00:00Z',
    unsubscribed_at: null,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: null,
  }
}

function activityRow(type: string, uuid: string, extra: Record<string, unknown> = {}) {
  return {
    type,
    occurred_at: '2026-12-01T12:00:00Z',
    email_uuid: uuid,
    campaign_id: null,
    campaign_name: '',
    url: '',
    detail: '',
    ...extra,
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

function itemResponse(data: unknown) {
  return { data: { success: true, data } }
}

// A full timeline page (the component loads 20 rows per page): only a full
// page offers Load more.
function fullActivityPage() {
  return Array.from({ length: 20 }, (_, i) => activityRow('opened', `uuid-${i}`))
}

// Mounted wrappers are tracked and unmounted after each test — leftover
// instances in the shared happy-dom document pollute later mounts.
const mounted: VueWrapper[] = []

async function mountDetail() {
  const wrapper = mount(SubscriberDetail, {
    global: { stubs: { 'router-link': true } },
  })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  vi.clearAllMocks()
  confirm.mockResolvedValue(true)
  subscribersApi.get.mockResolvedValue(itemResponse(subscriberRow()))
  subscribersApi.subscriberTags.mockResolvedValue(itemResponse([]))
  subscribersApi.activity.mockResolvedValue(paginated([
    activityRow('bounced', 'uuid-1', { detail: 'mailbox unavailable' }),
    activityRow('clicked', 'uuid-2', { url: 'https://example.test/offer', campaign_id: 11, campaign_name: 'Launch' }),
  ]))
  subscribersApi.unsubscribeReasons.mockResolvedValue(itemResponse({
    reasons: [
      { reason: 'too_frequent', count: 2 },
      { reason: '', count: 1 },
    ],
    by_list: [{ list_id: 3, list_name: 'Alpha', reason: 'too_frequent', count: 2 }],
  }))
})

afterEach(() => {
  while (mounted.length) mounted.pop()!.unmount()
})

describe('SubscriberDetail activity timeline', () => {
  it('renders the timeline newest first with a message link per row', async () => {
    const wrapper = await mountDetail()

    const rows = wrapper.findAll('.activity-item')
    expect(rows.length).toBe(2)
    expect(rows[0].text()).toContain('bounced')
    expect(rows[0].text()).toContain('mailbox unavailable')
    // The message reference links into the message-history view.
    expect(wrapper.html()).toContain('/emails/uuid-1')
    expect(rows[1].text()).toContain('clicked')
    expect(rows[1].text()).toContain('https://example.test/offer')
    expect(rows[1].text()).toContain('Launch')
  })

  it('shows the empty state when the subscriber has no activity', async () => {
    subscribersApi.activity.mockResolvedValue(paginated([]))
    const wrapper = await mountDetail()

    expect(wrapper.text()).toContain('No activity recorded yet.')
  })

  it('offers Load more while pages remain and appends the next page', async () => {
    subscribersApi.activity
      .mockResolvedValueOnce(paginated(fullActivityPage()))
      .mockResolvedValueOnce(paginated([activityRow('clicked', 'uuid-new')]))
    const wrapper = await mountDetail()

    expect(wrapper.findAll('.activity-item').length).toBe(20)
    const loadMore = wrapper.findAll('button').find((b) => b.text() === 'Load more')
    expect(loadMore).toBeDefined()

    await loadMore!.trigger('click')
    await flushPromises()

    expect(subscribersApi.activity).toHaveBeenLastCalledWith(5, 1, 20)
    expect(wrapper.findAll('.activity-item').length).toBe(21)
    // The last page came back short, so the affordance is gone.
    expect(wrapper.findAll('button').some((b) => b.text() === 'Load more')).toBe(false)
  })

  it('keeps the detail page usable when the timeline fails to load', async () => {
    subscribersApi.activity.mockRejectedValue(new Error('boom'))
    const wrapper = await mountDetail()

    expect(wrapper.text()).toContain('alice@test.local')
    expect(wrapper.text()).toContain('No activity recorded yet.')
  })
})

describe('SubscriberDetail unsubscribe reasons', () => {
  it('surfaces the reason breakdown with the per-list companion table', async () => {
    const wrapper = await mountDetail()

    const card = wrapper.findAll('.card').find((c) => c.find('h2').text() === 'Unsubscribe Reasons')
    expect(card).toBeDefined()
    const tables = card!.findAll('table')
    expect(tables.length).toBe(2)
    const reasonCells = tables[0].findAll('tbody tr').map((r) => r.findAll('td').map((td) => td.text()))
    expect(reasonCells).toEqual([
      ['too_frequent', '2'],
      ['Unspecified', '1'],
    ])
    expect(tables[1].text()).toContain('Alpha')
  })

  it('shows the empty state when no unsubscribes are recorded', async () => {
    subscribersApi.unsubscribeReasons.mockResolvedValue(itemResponse({ reasons: [], by_list: [] }))
    const wrapper = await mountDetail()

    expect(wrapper.text()).toContain('No unsubscribes recorded yet.')
  })
})
