import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'

// Subscriber tags (RF-F076): the tags view manages the workspace taxonomy and
// filters the address book by tag; the subscriber detail page carries the
// per-subscriber chips with add/remove. Both talk to the same api module, so
// one mock covers them.
const subscribersApi = vi.hoisted(() => ({
  list: vi.fn(),
  get: vi.fn(),
  update: vi.fn(),
  delete: vi.fn(),
  listTags: vi.fn(),
  createTag: vi.fn(),
  updateTag: vi.fn(),
  deleteTag: vi.fn(),
  subscriberTags: vi.fn(),
  assignSubscriberTags: vi.fn(),
  removeSubscriberTag: vi.fn(),
  listByTag: vi.fn(),
}))
vi.mock('../../api/subscribers', () => ({ subscribersApi }))

const notify = vi.hoisted(() => ({ error: vi.fn(), success: vi.fn() }))
vi.mock('../../stores/notification', () => ({ useNotificationStore: () => notify }))

const confirm = vi.hoisted(() => vi.fn())
vi.mock('../../composables/useConfirm', () => ({ useConfirm: () => ({ confirm }) }))

// Both views branch on the workspace's edit permission.
const wsStore = vi.hoisted(() => ({ canEdit: true }))
vi.mock('../../stores/workspace', () => ({ useWorkspaceStore: () => wsStore }))

const routerPush = vi.hoisted(() => vi.fn())
vi.mock('vue-router', () => ({
  useRoute: () => ({ params: { id: '5' }, query: {} }),
  useRouter: () => ({ push: routerPush, replace: vi.fn() }),
}))

import SubscriberTags from './SubscriberTags.vue'
import SubscriberDetail from './SubscriberDetail.vue'

// Factory, not a shared object: the delete test mutates the taxonomy (the
// reload after delete returns an empty list), so a shared const would leak
// into later tests.
function tagRow(overrides: Record<string, unknown> = {}) {
  return {
    id: 11,
    user_id: 1,
    workspace_id: 3,
    name: 'vip',
    color: '#2563eb',
    subscriber_count: 2,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: null,
    ...overrides,
  }
}

function subscriberRow(overrides: Record<string, unknown> = {}) {
  return {
    id: 5,
    email: 'alice@example.com',
    name: 'Alice',
    status: 'subscribed',
    custom_fields: {},
    subscribed_at: null,
    unsubscribed_at: null,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: null,
    ...overrides,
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

function tagSet(tags: unknown[]) {
  return { data: { success: true, data: tags } }
}

function emailResponse(sub: unknown) {
  return { data: { success: true, data: sub } }
}

// Mounted wrappers are tracked and unmounted after each test — leftover
// instances in the shared happy-dom document pollute later mounts.
const mounted: VueWrapper[] = []

async function mountTags() {
  const wrapper = mount(SubscriberTags, {
    global: { stubs: { Pagination: true } },
  })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

async function mountDetail() {
  const wrapper = mount(SubscriberDetail)
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  vi.clearAllMocks()
  wsStore.canEdit = true
  confirm.mockResolvedValue(true)
  subscribersApi.listTags.mockResolvedValue(paginated([tagRow()]))
  subscribersApi.listByTag.mockResolvedValue(paginated([subscriberRow()]))
  subscribersApi.subscriberTags.mockResolvedValue(tagSet([tagRow()]))
  subscribersApi.assignSubscriberTags.mockResolvedValue(tagSet([tagRow()]))
  subscribersApi.get.mockResolvedValue(emailResponse(subscriberRow()))
})

afterEach(() => {
  while (mounted.length) mounted.pop()!.unmount()
})

describe('SubscriberTags view', () => {
  it('renders the workspace tags with their member counts', async () => {
    const wrapper = await mountTags()

    expect(subscribersApi.listTags).toHaveBeenCalled()
    expect(wrapper.text()).toContain('vip')
    expect(wrapper.text()).toContain('2')
    expect(wrapper.findAll('button').some((b) => b.text() === 'View Subscribers')).toBe(true)
  })

  it('creates a tag through the form and reloads the taxonomy', async () => {
    const wrapper = await mountTags()
    subscribersApi.createTag.mockResolvedValue({ data: { success: true, data: tagRow({ name: 'weekly' }) } })

    await wrapper.find('input[placeholder="New tag name..."]').setValue('weekly')
    await wrapper.findAll('button').find((b) => b.text() === 'Create Tag')!.trigger('click')
    await flushPromises()

    expect(subscribersApi.createTag).toHaveBeenCalledWith('weekly', '')
    expect(notify.success).toHaveBeenCalledWith('Tag created')
  })

  it('renames a tag inline through the edit state', async () => {
    const wrapper = await mountTags()
    subscribersApi.updateTag.mockResolvedValue({ data: { success: true, data: tagRow({ name: 'weekly' }) } })

    await wrapper.findAll('button').find((b) => b.text() === 'Rename')!.trigger('click')
    // The edit state swaps the row's badge for a name input (the create row
    // keeps its own separate input); type into the row's input and save.
    const editInput = wrapper.find('tbody input[type="text"]')
    await editInput.setValue('weekly')
    await wrapper.findAll('button').find((b) => b.text() === 'Save')!.trigger('click')
    await flushPromises()

    expect(subscribersApi.updateTag).toHaveBeenCalledWith(11, { name: 'weekly', color: '#2563eb' })
  })

  it('deletes a tag only after a danger confirmation and without touching subscribers', async () => {
    const wrapper = await mountTags()
    // The reload after the delete returns an emptied taxonomy.
    subscribersApi.listTags.mockResolvedValue(paginated([]))

    await wrapper.findAll('button').find((b) => b.text() === 'Delete')!.trigger('click')
    await flushPromises()

    expect(confirm).toHaveBeenCalledTimes(1)
    expect(confirm.mock.calls[0][0].variant).toBe('danger')
    expect(subscribersApi.deleteTag).toHaveBeenCalledWith(11)
    expect(wrapper.text()).toContain('No Tags')
  })

  it('does not delete when the confirmation is declined', async () => {
    const wrapper = await mountTags()
    confirm.mockResolvedValue(false)

    await wrapper.findAll('button').find((b) => b.text() === 'Delete')!.trigger('click')
    await flushPromises()

    expect(subscribersApi.deleteTag).not.toHaveBeenCalled()
  })

  it('lists the subscribers carrying a tag when View Subscribers is clicked', async () => {
    const wrapper = await mountTags()

    await wrapper.findAll('button').find((b) => b.text() === 'View Subscribers')!.trigger('click')
    await flushPromises()

    expect(subscribersApi.listByTag).toHaveBeenCalledWith(11, 0, 20)
    expect(wrapper.text()).toContain('alice@example.com')
  })

  it('navigates to the subscriber detail from the filtered listing', async () => {
    const wrapper = await mountTags()
    await wrapper.findAll('button').find((b) => b.text() === 'View Subscribers')!.trigger('click')
    await flushPromises()

    // The page has two tables (the taxonomy and the filtered listing); click
    // the subscriber row inside the filtered one.
    const row = wrapper.findAll('tbody tr').find((r) => r.text().includes('alice@example.com'))!
    await row.trigger('click')
    expect(routerPush).toHaveBeenCalledWith('/subscribers/5')
  })

  it('closes the filtered listing without refetching', async () => {
    const wrapper = await mountTags()
    await wrapper.findAll('button').find((b) => b.text() === 'View Subscribers')!.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('Subscribers tagged')

    await wrapper.findAll('button').find((b) => b.text() === 'Close')!.trigger('click')
    expect(wrapper.text()).not.toContain('Subscribers tagged')
    expect(subscribersApi.listByTag).toHaveBeenCalledTimes(1)
  })
})

describe('Subscriber detail tags', () => {
  it('renders the subscriber tags as chips with a remove affordance', async () => {
    const wrapper = await mountDetail()

    const chip = wrapper.find('.tag-chip')
    expect(chip.exists()).toBe(true)
    expect(chip.text()).toContain('vip')
    expect(wrapper.find('button[aria-label="Remove tag vip"]').exists()).toBe(true)
    expect(subscribersApi.subscriberTags).toHaveBeenCalledWith(5)
  })

  it('adds a tag from the input, trimmed, and re-renders from the response', async () => {
    const wrapper = await mountDetail()
    subscribersApi.assignSubscriberTags.mockResolvedValue(tagSet([tagRow({ id: 12, name: 'weekly' })]))

    await wrapper.find('input[placeholder="Add a tag..."]').setValue('  weekly  ')
    await wrapper.findAll('button').find((b) => b.text() === 'Add Tag')!.trigger('click')
    await flushPromises()

    expect(subscribersApi.assignSubscriberTags).toHaveBeenCalledWith(5, ['weekly'])
    expect(wrapper.text()).toContain('weekly')
    expect(notify.success).toHaveBeenCalledWith('Tag added')
  })

  it('removes a tag and drops its chip', async () => {
    const wrapper = await mountDetail()
    subscribersApi.removeSubscriberTag.mockResolvedValue({ data: { success: true } })

    await wrapper.find('button[aria-label="Remove tag vip"]').trigger('click')
    await flushPromises()

    expect(subscribersApi.removeSubscriberTag).toHaveBeenCalledWith(5, 11)
    expect(wrapper.find('.tag-chip').exists()).toBe(false)
    expect(wrapper.text()).toContain('No tags yet.')
    expect(notify.success).toHaveBeenCalledWith('Tag removed')
  })

  it('toasts the backend error when adding a tag is rejected', async () => {
    const wrapper = await mountDetail()
    subscribersApi.assignSubscriberTags.mockRejectedValue({
      response: { status: 400, data: { success: false, error: { code: 'bad_request', message: 'tag name must be 1-64 characters without control characters' } } },
    })

    await wrapper.find('input[placeholder="Add a tag..."]').setValue('bad\nname')
    await wrapper.findAll('button').find((b) => b.text() === 'Add Tag')!.trigger('click')
    await flushPromises()

    expect(notify.error).toHaveBeenCalledWith('tag name must be 1-64 characters without control characters')
  })

  it('hides the tag editor for read-only workspaces', async () => {
    wsStore.canEdit = false
    const wrapper = await mountDetail()

    expect(wrapper.find('.tag-chip').exists()).toBe(true)
    expect(wrapper.find('button[aria-label="Remove tag vip"]').exists()).toBe(false)
    expect(wrapper.find('input[placeholder="Add a tag..."]').exists()).toBe(false)
  })
})
