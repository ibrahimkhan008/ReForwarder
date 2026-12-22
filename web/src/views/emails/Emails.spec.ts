import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'

// Cancel for scheduled send: the Cancel affordance must appear only while an
// email is scheduled, go through the confirmation, and the cancelled status
// must render as the terminal danger badge in the list and on the detail page.
const emailsApi = vi.hoisted(() => ({
  list: vi.fn(),
  get: vi.fn(),
  retry: vi.fn(),
  cancel: vi.fn(),
}))
vi.mock('../../api/emails', () => ({ emailsApi }))

// The list page loads server hosts and key names for its filter dropdowns.
const smtpApi = vi.hoisted(() => ({ list: vi.fn() }))
vi.mock('../../api/smtp', () => ({ smtpApi }))
const apiKeysApi = vi.hoisted(() => ({ list: vi.fn() }))
vi.mock('../../api/apikeys', () => ({ apiKeysApi }))

const notify = vi.hoisted(() => ({ error: vi.fn(), success: vi.fn() }))
vi.mock('../../stores/notification', () => ({ useNotificationStore: () => notify }))

const confirm = vi.hoisted(() => vi.fn())
vi.mock('../../composables/useConfirm', () => ({ useConfirm: () => ({ confirm }) }))

vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { id: 'em-1' }, query: {} }),
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
}))

import Emails from './Emails.vue'
import EmailDetail from './EmailDetail.vue'

// Factory, not a shared object: a successful cancel mutates the seeded row in
// place, so a shared const would leak the cancelled status into later tests.
function scheduledRow() {
  return {
    id: 1,
    uuid: 'em-1',
    user_id: 1,
    api_key_id: 3,
    smtp_hostname: 'smtp.example.test',
    sender: 'news@example.test',
    recipients: ['alice@example.com'],
    subject: 'Welcome',
    html_body: '<p>Hello</p>',
    text_body: 'Hello',
    attachments_json: '[]',
    headers_json: '{}',
    list_unsubscribe_url: '',
    list_unsubscribe_post: false,
    status: 'scheduled',
    error_message: '',
    retry_count: 0,
    created_at: '2026-01-01T00:00:00Z',
    sent_at: null,
    scheduled_at: '2026-01-02T00:00:00Z',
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

function emailResponse(em: unknown) {
  return { data: { success: true, data: em } }
}

// Mounted wrappers are tracked and unmounted after each test — leftover
// instances in the shared happy-dom document pollute later mounts.
const mounted: VueWrapper[] = []

async function mountList() {
  const wrapper = mount(Emails, {
    global: { stubs: { Pagination: true, MultiSelect: true } },
  })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

async function mountDetail() {
  const wrapper = mount(EmailDetail)
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  vi.clearAllMocks()
  confirm.mockResolvedValue(true)
  emailsApi.list.mockResolvedValue(paginated([scheduledRow()]))
  emailsApi.get.mockResolvedValue(emailResponse(scheduledRow()))
  emailsApi.cancel.mockResolvedValue(emailResponse({ id: 'em-1', status: 'cancelled' }))
  smtpApi.list.mockResolvedValue(paginated([]))
  apiKeysApi.list.mockResolvedValue(paginated([]))
})

afterEach(() => {
  while (mounted.length) mounted.pop()!.unmount()
})

describe('Emails list cancel', () => {
  it('offers Cancel only on scheduled rows', async () => {
    emailsApi.list.mockResolvedValue(paginated([
      scheduledRow(),
      { ...scheduledRow(), uuid: 'em-2', status: 'failed' },
      { ...scheduledRow(), uuid: 'em-3', status: 'delivered' },
    ]))
    const wrapper = await mountList()

    const cancelButtons = wrapper.findAll('button').filter((b) => b.text() === 'Cancel')
    expect(cancelButtons.length).toBe(1)
    // Failed rows keep their Retry affordance instead.
    expect(wrapper.findAll('button').some((b) => b.text() === 'Retry')).toBe(true)
  })

  it('renders the cancelled status as the terminal danger badge', async () => {
    emailsApi.list.mockResolvedValue(paginated([{ ...scheduledRow(), status: 'cancelled' }]))
    const wrapper = await mountList()

    const badge = wrapper.find('.badge-danger')
    expect(badge.exists()).toBe(true)
    expect(badge.text()).toBe('cancelled')
  })

  it('cancels a scheduled row after confirmation and updates it in place', async () => {
    const wrapper = await mountList()

    await wrapper.findAll('button').find((b) => b.text() === 'Cancel')!.trigger('click')
    await flushPromises()

    expect(confirm).toHaveBeenCalledTimes(1)
    expect(confirm.mock.calls[0][0].variant).toBe('danger')
    expect(emailsApi.cancel).toHaveBeenCalledWith('em-1')
    const badge = wrapper.find('.badge-danger')
    expect(badge.exists()).toBe(true)
    expect(badge.text()).toBe('cancelled')
    expect(notify.success).toHaveBeenCalledWith('Email cancelled')
    // No longer scheduled, so the row's Cancel affordance is gone.
    expect(wrapper.findAll('button').some((b) => b.text() === 'Cancel')).toBe(false)
  })

  it('does not call the API when the confirmation is declined', async () => {
    confirm.mockResolvedValue(false)
    const wrapper = await mountList()

    await wrapper.findAll('button').find((b) => b.text() === 'Cancel')!.trigger('click')
    await flushPromises()

    expect(emailsApi.cancel).not.toHaveBeenCalled()
  })

  it('toasts the backend error when the cancel is rejected', async () => {
    emailsApi.cancel.mockRejectedValue({
      response: { status: 400, data: { success: false, error: { code: 'bad_request', message: 'email is not scheduled' } } },
    })
    const wrapper = await mountList()

    await wrapper.findAll('button').find((b) => b.text() === 'Cancel')!.trigger('click')
    await flushPromises()

    expect(notify.error).toHaveBeenCalledWith('email is not scheduled')
  })
})

describe('Email detail cancel', () => {
  it('offers Cancel only while the email is scheduled', async () => {
    const wrapper = await mountDetail()
    expect(wrapper.findAll('button').some((b) => b.text() === 'Cancel')).toBe(true)

    emailsApi.get.mockResolvedValue(emailResponse({ ...scheduledRow(), status: 'failed' }))
    const failed = await mountDetail()
    expect(failed.findAll('button').some((b) => b.text() === 'Cancel')).toBe(false)
    // Failed emails keep their Retry affordance instead.
    expect(failed.findAll('button').some((b) => b.text() === 'Retry')).toBe(true)
  })

  it('cancels after confirmation, updates the status, and toasts success', async () => {
    const wrapper = await mountDetail()

    await wrapper.findAll('button').find((b) => b.text() === 'Cancel')!.trigger('click')
    await flushPromises()

    expect(confirm).toHaveBeenCalledTimes(1)
    expect(confirm.mock.calls[0][0].variant).toBe('danger')
    expect(emailsApi.cancel).toHaveBeenCalledWith('em-1')
    const badge = wrapper.find('.badge-danger')
    expect(badge.exists()).toBe(true)
    expect(badge.text()).toBe('cancelled')
    expect(notify.success).toHaveBeenCalledWith('Email cancelled')
    // No longer scheduled, so the Cancel affordance is gone.
    expect(wrapper.findAll('button').some((b) => b.text() === 'Cancel')).toBe(false)
    // The Scheduled At row stays meaningful for a cancelled email.
    expect(wrapper.text()).toContain('Scheduled At')
  })

  it('treats a 404 from cancel as not found', async () => {
    emailsApi.cancel.mockRejectedValue({
      response: { status: 404, data: { success: false, error: { code: 'not_found', message: 'not found' } } },
    })
    const wrapper = await mountDetail()

    await wrapper.findAll('button').find((b) => b.text() === 'Cancel')!.trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('Email not found')
  })
})
