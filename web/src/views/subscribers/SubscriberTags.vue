<script setup lang="ts">
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { subscribersApi, type SubscriberTagUsage } from '../../api/subscribers'
import type { Pageable, Subscriber, SubscriberStatus } from '../../api/types'
import Pagination from '../../components/Pagination.vue'
import { useNotificationStore } from '../../stores/notification'
import { useConfirm } from '../../composables/useConfirm'
import { useWorkspaceStore } from '../../stores/workspace'

// Subscriber tags (RF-F076 / GAP-29): the workspace tag taxonomy and the
// tag-filtered contact listing. Tagging lives on the subscriber records, so
// every list row here resolves to a subscriber — this view is the list-view
// entry point that filters the address book by tag.
const router = useRouter()
const notify = useNotificationStore()
const wsStore = useWorkspaceStore()
const { confirm } = useConfirm()

const tags = ref<SubscriberTagUsage[]>([])
const loading = ref(true)
const creating = ref(false)
const createName = ref('')
const createColor = ref('')

// Inline rename/recolor state (one tag at a time).
const editingTagId = ref<number | null>(null)
const editName = ref('')
const editColor = ref('')
const savingTag = ref(false)

// The tag-filtered subscriber listing.
const selectedTagId = ref<number | null>(null)
const selectedTagName = ref('')
const taggedSubscribers = ref<Subscriber[]>([])
const taggedLoading = ref(false)
const taggedPageable = ref<Pageable>({ current_page: 0, size: 20, total_pages: 0, total_elements: 0, empty: true })

async function loadTags() {
  loading.value = true
  try {
    const res = await subscribersApi.listTags(0, 500)
    tags.value = res.data.data ?? []
  } catch (e: any) {
    notify.error(e?.response?.data?.error?.message || 'Failed to load tags')
  } finally {
    loading.value = false
  }
}

loadTags()

async function createTag() {
  const name = createName.value.trim()
  if (!name) return
  creating.value = true
  try {
    await subscribersApi.createTag(name, createColor.value.trim())
    notify.success('Tag created')
    createName.value = ''
    createColor.value = ''
    await loadTags()
  } catch (e: any) {
    notify.error(e?.response?.data?.error?.message || 'Failed to create tag')
  } finally {
    creating.value = false
  }
}

function startEdit(tag: SubscriberTagUsage) {
  editingTagId.value = tag.id
  editName.value = tag.name
  editColor.value = tag.color
}

function cancelEdit() {
  editingTagId.value = null
  editName.value = ''
  editColor.value = ''
}

async function saveEdit(tag: SubscriberTagUsage) {
  const name = editName.value.trim()
  if (!name) return
  savingTag.value = true
  try {
    await subscribersApi.updateTag(tag.id, { name, color: editColor.value.trim() })
    notify.success('Tag updated')
    cancelEdit()
    await loadTags()
    // A renamed tag keeps its listing; refresh the header label if selected.
    if (selectedTagId.value === tag.id) selectedTagName.value = name
  } catch (e: any) {
    notify.error(e?.response?.data?.error?.message || 'Failed to update tag')
  } finally {
    savingTag.value = false
  }
}

async function deleteTag(tag: SubscriberTagUsage) {
  const confirmed = await confirm({
    title: 'Delete Tag',
    message: `Remove the tag "${tag.name}" from ${tag.subscriber_count} subscriber${tag.subscriber_count === 1 ? '' : 's'}? The subscribers themselves are not deleted.`,
    confirmText: 'Delete',
    variant: 'danger',
  })
  if (!confirmed) return
  try {
    await subscribersApi.deleteTag(tag.id)
    notify.success('Tag deleted')
    if (selectedTagId.value === tag.id) clearSelection()
    await loadTags()
  } catch (e: any) {
    notify.error(e?.response?.data?.error?.message || 'Failed to delete tag')
  }
}

function selectTag(tag: SubscriberTagUsage) {
  selectedTagId.value = tag.id
  selectedTagName.value = tag.name
  loadTagged(0)
}

function clearSelection() {
  selectedTagId.value = null
  selectedTagName.value = ''
  taggedSubscribers.value = []
  taggedPageable.value = { current_page: 0, size: 20, total_pages: 0, total_elements: 0, empty: true }
}

async function loadTagged(page: number) {
  if (selectedTagId.value === null) return
  taggedLoading.value = true
  try {
    const res = await subscribersApi.listByTag(selectedTagId.value, page, taggedPageable.value.size)
    taggedSubscribers.value = res.data.data ?? []
    taggedPageable.value = res.data.pageable
  } catch (e: any) {
    notify.error(e?.response?.data?.error?.message || 'Failed to load tagged subscribers')
  } finally {
    taggedLoading.value = false
  }
}

function statusBadgeClass(status: SubscriberStatus): string {
  switch (status) {
    case 'subscribed': return 'badge badge-success'
    case 'unsubscribed': return 'badge badge-neutral'
    case 'bounced': return 'badge badge-danger'
    case 'complained': return 'badge badge-danger'
    default: return 'badge'
  }
}

function formatDate(dateStr: string): string {
  return new Date(dateStr).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' })
}
</script>

<template>
  <div>
    <div class="page-header">
      <h1>Subscriber Tags</h1>
    </div>

    <div class="card" style="margin-bottom: 24px">
      <div class="card-header">
        <h2>Tags</h2>
      </div>
      <div class="card-body">
        <div v-if="wsStore.canEdit" class="tag-create">
          <input
            v-model="createName"
            type="text"
            class="form-input"
            placeholder="New tag name..."
            @keydown.enter.prevent="createTag"
          />
          <input
            v-model="createColor"
            type="text"
            class="form-input"
            placeholder="#2563eb (optional)"
            style="max-width: 180px"
          />
          <button class="btn btn-primary" :disabled="creating || !createName.trim()" @click="createTag">
            {{ creating ? 'Creating...' : 'Create Tag' }}
          </button>
        </div>

        <div v-if="loading" class="loading-page">
          <div class="spinner"></div>
        </div>

        <template v-else>
          <div v-if="tags.length === 0" class="empty-state">
            <h3>No Tags</h3>
            <p>Create a tag, then attach it to subscribers from their detail pages.</p>
          </div>

          <div v-else class="table-wrapper">
            <table>
              <thead>
                <tr>
                  <th>Tag</th>
                  <th>Subscribers</th>
                  <th>Created</th>
                  <th></th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="tag in tags" :key="tag.id">
                  <td>
                    <template v-if="editingTagId === tag.id">
                      <input v-model="editName" type="text" class="form-input" style="max-width: 200px" @keydown.enter.prevent="saveEdit(tag)" />
                    </template>
                    <template v-else>
                      <span class="badge badge-info">{{ tag.name }}</span>
                    </template>
                  </td>
                  <td class="num">{{ tag.subscriber_count }}</td>
                  <td>{{ formatDate(tag.created_at) }}</td>
                  <td style="text-align: right; white-space: nowrap">
                    <template v-if="wsStore.canEdit && editingTagId === tag.id">
                      <input v-model="editColor" type="text" class="form-input" placeholder="color" style="max-width: 120px" />
                      <button class="btn btn-primary btn-sm" :disabled="savingTag || !editName.trim()" @click="saveEdit(tag)">Save</button>
                      <button class="btn btn-secondary btn-sm" @click="cancelEdit">Cancel</button>
                    </template>
                    <template v-else>
                      <button class="btn btn-secondary btn-sm" @click="selectTag(tag)">View Subscribers</button>
                      <button v-if="wsStore.canEdit" class="btn btn-secondary btn-sm" @click="startEdit(tag)">Rename</button>
                      <button v-if="wsStore.canEdit" class="btn btn-danger btn-sm" @click="deleteTag(tag)">Delete</button>
                    </template>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </template>
      </div>
    </div>

    <!-- Tag-filtered subscriber listing -->
    <div v-if="selectedTagId !== null" class="card">
      <div class="card-header" style="display: flex; align-items: center; gap: 12px">
        <h2>Subscribers tagged <span class="badge badge-info">{{ selectedTagName }}</span></h2>
        <button class="btn btn-secondary btn-sm" style="margin-left: auto" @click="clearSelection">Close</button>
      </div>
      <div class="card-body">
        <div v-if="taggedLoading" class="loading-page">
          <div class="spinner"></div>
        </div>

        <template v-else>
          <div v-if="taggedSubscribers.length === 0" class="empty-state">
            <h3>No Subscribers</h3>
            <p>No subscribers carry this tag yet.</p>
          </div>

          <template v-else>
            <div class="table-wrapper">
              <table>
                <thead>
                  <tr>
                    <th>Email</th>
                    <th>Name</th>
                    <th>Status</th>
                    <th>Created</th>
                  </tr>
                </thead>
                <tbody>
                  <tr
                    v-for="sub in taggedSubscribers"
                    :key="sub.id"
                    style="cursor: pointer"
                    @click="router.push(`/subscribers/${sub.id}`)"
                  >
                    <td class="cell-mono">{{ sub.email }}</td>
                    <td>{{ sub.name || '-' }}</td>
                    <td><span :class="statusBadgeClass(sub.status)">{{ sub.status }}</span></td>
                    <td>{{ formatDate(sub.created_at) }}</td>
                  </tr>
                </tbody>
              </table>
            </div>

            <Pagination :pageable="taggedPageable" @page="loadTagged" />
          </template>
        </template>
      </div>
    </div>
  </div>
</template>

<style scoped>
/* Addresses render in the mono face — technical values read as data. */
.cell-mono {
  font-family: var(--font-mono);
  font-size: 13px;
}
/* Counts read as figures — tabular numerals. */
.num {
  font-variant-numeric: tabular-nums;
}
.tag-create {
  display: flex;
  gap: 8px;
  margin-bottom: 16px;
  max-width: 640px;
}
.tag-create .form-input:first-child {
  flex: 1;
}
</style>
