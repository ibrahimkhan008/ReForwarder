import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'

// Send test event (GAP-18): the affordance must confirm before dispatching,
// call the test-fire endpoint with the row's first subscribed event, and
// toast a distinct feedback state for delivered / filtered / failed outcomes.
const webhooksApi = vi.hoisted(() => ({
  list: vi.fn(),
  create: vi.fn(),
  delete: vi.fn(),
  testFire: vi.fn(),
}))
vi.mock('../../api/webhooks', () => ({ webhooksApi }))

const notify = vi.hoisted(() => ({ error: vi.fn(), success: vi.fn(), info: vi.fn() }))
vi.mock('../../stores/notification', () => ({ useNotificationStore: () => notify }))

const confirm = vi.hoisted(() => vi.fn())
vi.mock('../../composables/useConfirm', () => ({ useConfirm: () => ({ confirm }) }))

// The list page's action buttons are gated on the workspace edit permission.
const workspace = vi.hoisted(() => ({ canEdit: true }))
vi.mock('../../stores/workspace', () => ({ useWorkspaceStore: () => workspace }))

// usePagination reads the page from the route query on mount.
vi.mock('vue-router', () => ({
  useRoute: () => ({ params: {}, query: {} }),
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
}))

import Webhooks from './Webhooks.vue'

// Factory, not a shared object: each test gets its own row so mutations never
// leak between tests.
function webhookRow() {
  return {
    id: 1,
    user_id: 1,
    url: 'https://hooks.example.test/fire',
    events: ['email.sent', 'email.failed'],
    filters: [] as string[] | null,
    secret: undefined,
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

function testFireResponse(result: Record<string, unknown>) {
  return { data: { success: true, data: result } }
}

// Mounted wrappers are tracked and unmounted after each test — leftover
// instances in the shared happy-dom document pollute later mounts.
const mounted: VueWrapper[] = []

async function mountView() {
  const wrapper = mount(Webhooks, {
    global: { stubs: { Pagination: true } },
  })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  vi.clearAllMocks()
  confirm.mockResolvedValue(true)
  workspace.canEdit = true
  webhooksApi.list.mockResolvedValue(paginated([webhookRow()]))
})

afterEach(() => {
  while (mounted.length) mounted.pop()!.unmount()
})

describe('Webhooks list test fire', () => {
  it('offers Send test alongside Delete on editable rows', async () => {
    webhooksApi.list.mockResolvedValue(paginated([webhookRow(), { ...webhookRow(), id: 2 }]))
    const wrapper = await mountView()

    expect(wrapper.findAll('button').filter((b) => b.text() === 'Send test').length).toBe(2)

    // Viewers get neither affordance.
    workspace.canEdit = false
    const viewer = await mountView()
    expect(viewer.findAll('button').some((b) => b.text() === 'Send test')).toBe(false)
    expect(viewer.findAll('button').some((b) => b.text() === 'Delete')).toBe(false)
    workspace.canEdit = true
  })

  it('sends a test event after confirmation, sampling the first subscribed event', async () => {
    webhooksApi.testFire.mockResolvedValue(
      testFireResponse({ webhook_id: 1, event: 'email.sent', delivery_id: 9, status: 'success', http_status_code: 200, filtered: false }),
    )
    const wrapper = await mountView()

    await wrapper.findAll('button').find((b) => b.text() === 'Send test')!.trigger('click')
    await flushPromises()

    expect(confirm).toHaveBeenCalledTimes(1)
    expect(confirm.mock.calls[0][0].title).toBe('Send Test Event')
    expect(webhooksApi.testFire).toHaveBeenCalledWith(1, { event: 'email.sent' })
    expect(notify.success).toHaveBeenCalledWith('Test event delivered (HTTP 200)')
    // The in-flight marker is released once the outcome lands.
    expect(wrapper.findAll('button').some((b) => b.text() === 'Sending...')).toBe(false)
  })

  it('does not call the API when the confirmation is declined', async () => {
    confirm.mockResolvedValue(false)
    const wrapper = await mountView()

    await wrapper.findAll('button').find((b) => b.text() === 'Send test')!.trigger('click')
    await flushPromises()

    expect(webhooksApi.testFire).not.toHaveBeenCalled()
  })

  it('toasts a distinct feedback state when the filters exclude the sample', async () => {
    webhooksApi.testFire.mockResolvedValue(
      testFireResponse({ webhook_id: 1, event: 'email.sent', delivery_id: 0, status: '', http_status_code: 0, filtered: true }),
    )
    const wrapper = await mountView()

    await wrapper.findAll('button').find((b) => b.text() === 'Send test')!.trigger('click')
    await flushPromises()

    expect(notify.info).toHaveBeenCalledWith('Test event was excluded by this webhook\'s sender filters — nothing was sent')
    expect(notify.success).not.toHaveBeenCalled()
  })

  it('reports a failed test fire with the recorded outcome', async () => {
    webhooksApi.testFire.mockResolvedValue(
      testFireResponse({
        webhook_id: 1,
        event: 'email.sent',
        delivery_id: 3,
        status: 'failed',
        http_status_code: 0,
        error_message: 'webhook destination blocked by security policy',
        filtered: false,
      }),
    )
    const wrapper = await mountView()

    await wrapper.findAll('button').find((b) => b.text() === 'Send test')!.trigger('click')
    await flushPromises()

    expect(notify.error).toHaveBeenCalledWith('Test event failed: webhook destination blocked by security policy')
    expect(notify.success).not.toHaveBeenCalled()
  })

  it('toasts the backend error when the test fire is rejected', async () => {
    webhooksApi.testFire.mockRejectedValue({
      response: { status: 400, data: { success: false, error: { code: 'bad_request', message: 'this webhook is not subscribed to email.sent' } } },
    })
    const wrapper = await mountView()

    await wrapper.findAll('button').find((b) => b.text() === 'Send test')!.trigger('click')
    await flushPromises()

    expect(notify.error).toHaveBeenCalledWith('this webhook is not subscribed to email.sent')
  })
})
