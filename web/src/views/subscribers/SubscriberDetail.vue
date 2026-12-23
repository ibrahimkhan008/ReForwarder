<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  subscribersApi,
  type SubscriberActivityItem,
  type SubscriberTag,
  type UnsubscribeReasonCount,
  type UnsubscribeListReasonCount,
} from '../../api/subscribers'
import type { Subscriber, SubscriberStatus } from '../../api/types'
import { useNotificationStore } from '../../stores/notification'
import { useConfirm } from '../../composables/useConfirm'
import { useWorkspaceStore } from '../../stores/workspace'

const route = useRoute()
const router = useRouter()
const notify = useNotificationStore()
const wsStore = useWorkspaceStore()
const { confirm } = useConfirm()

const loading = ref(true)
const saving = ref(false)
const subscriber = ref<Subscriber | null>(null)

const editForm = ref({
  email: '',
  name: '',
  status: '' as SubscriberStatus,
  custom_fields: '',
})

// Tags (RF-F076): chips with add/remove. The autocomplete options come from
// the workspace's tag listing; unknown labels are created on assign.
const subscriberTags = ref<SubscriberTag[]>([])
const tagOptions = ref<string[]>([])
const tagDraft = ref('')
const addingTag = ref(false)
const removingTagId = ref<number | null>(null)

// Contact activity timeline (GAP-32): the subscriber's message events, loaded
// newest first in pages, extended with a Load-more affordance until exhausted.
const ACTIVITY_PAGE = 20
const activityItems = ref<SubscriberActivityItem[]>([])
const activityExhausted = ref(true)
const activityLoadingMore = ref(false)

// Unsubscribe reasons (GAP-32): the workspace-wide opt-out breakdown with its
// per-list companion rows.
const unsubscribeReasons = ref<UnsubscribeReasonCount[]>([])
const unsubscribeReasonsByList = ref<UnsubscribeListReasonCount[]>([])

onMounted(async () => {
  try {
    const id = Number(route.params.id)
    const res = await subscribersApi.get(id)
    subscriber.value = res.data.data
    editForm.value = {
      email: subscriber.value.email,
      name: subscriber.value.name,
      status: subscriber.value.status,
      custom_fields: JSON.stringify(subscriber.value.custom_fields || {}, null, 2),
    }
    await loadTags()
    if (wsStore.canEdit) await loadTagOptions()
    await loadActivity()
    await loadUnsubscribeReasons()
  } catch {
    notify.error('Failed to load subscriber')
  } finally {
    loading.value = false
  }
})

async function loadTags() {
  if (!subscriber.value) return
  try {
    const res = await subscribersApi.subscriberTags(subscriber.value.id)
    subscriberTags.value = res.data.data ?? []
  } catch {
    // Tag loading is supplementary — the detail page stays usable.
    subscriberTags.value = []
  }
}

// The autocomplete listing is the workspace's whole taxonomy (labels are
// unique per workspace), fetched once for the datalist.
async function loadTagOptions() {
  try {
    const res = await subscribersApi.listTags(0, 200)
    tagOptions.value = (res.data.data ?? []).map((tag) => tag.name)
  } catch {
    tagOptions.value = []
  }
}

async function addTag() {
  if (!subscriber.value) return
  const name = tagDraft.value.trim()
  if (!name) return
  addingTag.value = true
  try {
    // Assigning an existing label re-attaches it; a new label is created.
    const res = await subscribersApi.assignSubscriberTags(subscriber.value.id, [name])
    subscriberTags.value = res.data.data ?? []
    tagDraft.value = ''
    notify.success('Tag added')
  } catch (e: any) {
    notify.error(e?.response?.data?.error?.message || 'Failed to add tag')
  } finally {
    addingTag.value = false
  }
}

async function removeTag(tag: SubscriberTag) {
  if (!subscriber.value) return
  removingTagId.value = tag.id
  try {
    await subscribersApi.removeSubscriberTag(subscriber.value.id, tag.id)
    subscriberTags.value = subscriberTags.value.filter((t) => t.id !== tag.id)
    notify.success('Tag removed')
  } catch (e: any) {
    notify.error(e?.response?.data?.error?.message || 'Failed to remove tag')
  } finally {
    removingTagId.value = null
  }
}

// The timeline is supplementary to the detail page: a failed load leaves an
// empty section instead of failing the whole view (the tags posture).
async function loadActivity() {
  if (!subscriber.value) return
  try {
    const res = await subscribersApi.activity(subscriber.value.id, 0, ACTIVITY_PAGE)
    const rows = res.data.data ?? []
    activityItems.value = rows
    activityExhausted.value = rows.length < ACTIVITY_PAGE
  } catch {
    activityItems.value = []
    activityExhausted.value = true
  }
}

async function loadMoreActivity() {
  if (!subscriber.value || activityLoadingMore.value || activityExhausted.value) return
  activityLoadingMore.value = true
  try {
    const page = Math.floor(activityItems.value.length / ACTIVITY_PAGE)
    const res = await subscribersApi.activity(subscriber.value.id, page, ACTIVITY_PAGE)
    const rows = res.data.data ?? []
    activityItems.value = activityItems.value.concat(rows)
    activityExhausted.value = rows.length < ACTIVITY_PAGE
  } catch {
    notify.error('Failed to load more activity')
  } finally {
    activityLoadingMore.value = false
  }
}

async function loadUnsubscribeReasons() {
  try {
    const res = await subscribersApi.unsubscribeReasons()
    unsubscribeReasons.value = res.data.data?.reasons ?? []
    unsubscribeReasonsByList.value = res.data.data?.by_list ?? []
  } catch {
    unsubscribeReasons.value = []
    unsubscribeReasonsByList.value = []
  }
}

function activityBadgeClass(type: string): string {
  switch (type) {
    case 'delivered': return 'badge badge-success'
    case 'sent':
    case 'opened':
    case 'clicked': return 'badge badge-info'
    case 'bounced':
    case 'failed':
    case 'complained': return 'badge badge-danger'
    case 'unsubscribed': return 'badge badge-neutral'
    default: return 'badge'
  }
}

// The backend aggregates rows without a captured reason under ''; label them
// instead of rendering a blank reason.
function reasonLabel(reason: string): string {
  return reason === '' ? 'Unspecified' : reason
}

async function saveSubscriber() {
  if (!subscriber.value) return
  saving.value = true
  try {
    let customFields: Record<string, any> = {}
    if (editForm.value.custom_fields.trim()) {
      customFields = JSON.parse(editForm.value.custom_fields)
    }
    const res = await subscribersApi.update(subscriber.value.id, {
      email: editForm.value.email.trim(),
      name: editForm.value.name.trim(),
      status: editForm.value.status,
      custom_fields: customFields,
    })
    subscriber.value = res.data.data
    notify.success('Subscriber updated')
  } catch (e: any) {
    if (e instanceof SyntaxError) {
      notify.error('Invalid JSON in custom fields')
    } else {
      notify.error(e?.response?.data?.error?.message || 'Failed to update subscriber')
    }
  } finally {
    saving.value = false
  }
}

async function deleteSubscriber() {
  if (!subscriber.value) return
  const confirmed = await confirm({
    title: 'Delete Subscriber',
    message: `Are you sure you want to delete "${subscriber.value.email}"? This action cannot be undone.`,
    confirmText: 'Delete',
    variant: 'danger',
  })
  if (!confirmed) return
  try {
    await subscribersApi.delete(subscriber.value.id)
    notify.success('Subscriber deleted')
    router.push('/subscribers')
  } catch {
    notify.error('Failed to delete subscriber')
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

function formatDate(date: string | null) {
  if (!date) return '-'
  return new Date(date).toLocaleString()
}

const customFieldEntries = (fields: Record<string, any>) => {
  if (!fields) return []
  return Object.entries(fields)
}
</script>

<template>
  <div>
    <div class="page-header">
      <h1>Subscriber Detail</h1>
      <div style="display: flex; gap: 8px">
        <button class="btn btn-secondary" @click="router.push('/subscribers')">Back to Subscribers</button>
      </div>
    </div>

    <div v-if="loading" class="loading-page">
      <div class="spinner"></div>
    </div>

    <template v-else-if="subscriber">
      <div class="card" style="margin-bottom: 24px">
        <div class="card-header">
          <h2 class="detail-email">{{ subscriber.email }}</h2>
          <span :class="statusBadgeClass(subscriber.status)">{{ subscriber.status }}</span>
        </div>
        <div class="card-body">
          <div class="form-group">
            <label class="form-label">Email</label>
            <input v-model="editForm.email" type="email" class="form-input" />
          </div>
          <div class="form-group">
            <label class="form-label">Name</label>
            <input v-model="editForm.name" type="text" class="form-input" />
          </div>
          <div class="form-group">
            <label class="form-label">Status</label>
            <select v-model="editForm.status" class="form-select">
              <option value="subscribed">Subscribed</option>
              <option value="unsubscribed">Unsubscribed</option>
              <option value="bounced">Bounced</option>
              <option value="complained">Complained</option>
            </select>
          </div>
          <div class="form-group">
            <label class="form-label">Custom Fields (JSON)</label>
            <textarea v-model="editForm.custom_fields" class="form-input" rows="6"></textarea>
          </div>
          <div v-if="wsStore.canEdit" style="display: flex; gap: 8px; margin-top: 16px">
            <button class="btn btn-primary" :disabled="saving" @click="saveSubscriber">
              {{ saving ? 'Saving...' : 'Save Changes' }}
            </button>
            <button class="btn btn-danger" @click="deleteSubscriber">Delete</button>
          </div>
        </div>
      </div>

      <div class="card" style="margin-bottom: 24px">
        <div class="card-header">
          <h2>Tags</h2>
        </div>
        <div class="card-body">
          <div v-if="subscriberTags.length === 0" class="empty-state">
            <p>No tags yet.</p>
          </div>
          <div v-else class="tag-chips">
            <span v-for="tag in subscriberTags" :key="tag.id" class="badge badge-info tag-chip">
              {{ tag.name }}
              <button
                v-if="wsStore.canEdit"
                type="button"
                class="tag-chip-remove"
                :disabled="removingTagId === tag.id"
                :aria-label="`Remove tag ${tag.name}`"
                @click="removeTag(tag)"
              >&times;</button>
            </span>
          </div>
          <div v-if="wsStore.canEdit" class="tag-add">
            <input
              v-model="tagDraft"
              type="text"
              class="form-input"
              list="subscriber-tag-options"
              placeholder="Add a tag..."
              @keydown.enter.prevent="addTag"
            />
            <datalist id="subscriber-tag-options">
              <option v-for="option in tagOptions" :key="option" :value="option"></option>
            </datalist>
            <button class="btn btn-secondary" :disabled="addingTag || !tagDraft.trim()" @click="addTag">
              {{ addingTag ? 'Adding...' : 'Add Tag' }}
            </button>
          </div>
        </div>
      </div>

      <div class="card" style="margin-bottom: 24px">
        <div class="card-header">
          <h2>Activity</h2>
        </div>
        <div class="card-body">
          <div v-if="activityItems.length === 0" class="empty-state">
            <p>No activity recorded yet.</p>
          </div>
          <ul v-else class="activity-list">
            <li v-for="(item, idx) in activityItems" :key="idx" class="activity-item">
              <span :class="activityBadgeClass(item.type)">{{ item.type }}</span>
              <span class="num activity-when">{{ formatDate(item.occurred_at) }}</span>
              <router-link class="activity-msg" :to="`/emails/${item.email_uuid}`">
                Message {{ item.email_uuid.slice(0, 8) }}
              </router-link>
              <span v-if="item.campaign_name" class="activity-campaign">{{ item.campaign_name }}</span>
              <span v-if="item.url" class="cell-mono">{{ item.url }}</span>
              <span v-if="item.detail" class="activity-detail">{{ item.detail }}</span>
            </li>
          </ul>
          <div v-if="!activityExhausted" style="margin-top: 12px">
            <button class="btn btn-secondary" :disabled="activityLoadingMore" @click="loadMoreActivity">
              {{ activityLoadingMore ? 'Loading...' : 'Load more' }}
            </button>
          </div>
        </div>
      </div>

      <div class="card" style="margin-bottom: 24px">
        <div class="card-header">
          <h2>Unsubscribe Reasons</h2>
        </div>
        <div class="card-body">
          <p class="reason-hint">Why contacts opted out across this workspace's lists.</p>
          <div v-if="unsubscribeReasons.length === 0" class="empty-state">
            <p>No unsubscribes recorded yet.</p>
          </div>
          <table v-else>
            <thead>
              <tr>
                <th>Reason</th>
                <th>Count</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="row in unsubscribeReasons" :key="row.reason">
                <td>{{ reasonLabel(row.reason) }}</td>
                <td class="num">{{ row.count }}</td>
              </tr>
            </tbody>
          </table>
          <template v-if="unsubscribeReasonsByList.length > 0">
            <h3 class="reason-list-title">By list</h3>
            <table>
              <thead>
                <tr>
                  <th>List</th>
                  <th>Reason</th>
                  <th>Count</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="(row, idx) in unsubscribeReasonsByList" :key="idx">
                  <td>{{ row.list_name }}</td>
                  <td>{{ reasonLabel(row.reason) }}</td>
                  <td class="num">{{ row.count }}</td>
                </tr>
              </tbody>
            </table>
          </template>
        </div>
      </div>

      <div class="card" style="margin-bottom: 24px">
        <div class="card-header">
          <h2>Custom Fields</h2>
        </div>
        <div class="card-body">
          <div v-if="customFieldEntries(subscriber.custom_fields).length === 0" class="empty-state">
            <p>No custom fields set.</p>
          </div>
          <table v-else>
            <thead>
              <tr>
                <th>Field</th>
                <th>Value</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="[key, value] in customFieldEntries(subscriber.custom_fields)" :key="key">
                <td style="font-weight: 600">{{ key }}</td>
                <td class="cell-mono">{{ typeof value === 'object' ? JSON.stringify(value) : String(value) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>

      <div class="card">
        <div class="card-header">
          <h2>Details</h2>
        </div>
        <div class="card-body">
          <table>
            <tbody>
              <tr>
                <td style="font-weight: 600; width: 160px">Subscribed At</td>
                <td class="num">{{ formatDate(subscriber.subscribed_at) }}</td>
              </tr>
              <tr>
                <td style="font-weight: 600">Unsubscribed At</td>
                <td class="num">{{ formatDate(subscriber.unsubscribed_at) }}</td>
              </tr>
              <tr>
                <td style="font-weight: 600">Created At</td>
                <td class="num">{{ formatDate(subscriber.created_at) }}</td>
              </tr>
              <tr>
                <td style="font-weight: 600">Updated At</td>
                <td class="num">{{ formatDate(subscriber.updated_at) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </template>

    <div v-else class="empty-state">
      <h3>Subscriber not found</h3>
      <p>The subscriber you are looking for does not exist.</p>
    </div>
  </div>
</template>

<style scoped>
/* Addresses and serialized data render in the mono face — technical values read as data. */
.detail-email,
.cell-mono {
  font-family: var(--font-mono);
}
.detail-email {
  font-size: 15px;
  letter-spacing: -0.01em;
}
.cell-mono {
  font-size: 13px;
}
/* Timestamps read as figures — tabular numerals. */
.num {
  font-variant-numeric: tabular-nums;
}
/* Tag chips (RF-F076): inline labels with an inline remove affordance. */
.tag-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.tag-chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.tag-chip-remove {
  border: none;
  background: none;
  padding: 0;
  font: inherit;
  line-height: 1;
  cursor: pointer;
  color: inherit;
  opacity: 0.7;
}
.tag-chip-remove:hover {
  opacity: 1;
}
.tag-add {
  display: flex;
  gap: 8px;
  margin-top: 12px;
  max-width: 420px;
}
.tag-add .form-input {
  flex: 1;
}
/* Activity timeline (GAP-32): one row per lifecycle event, the message
   reference in the mono face — it links into the message-history view. */
.activity-list {
  list-style: none;
  margin: 0;
  padding: 0;
}
.activity-item {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 10px;
  padding: 8px 0;
  border-bottom: 1px solid rgba(128, 128, 128, 0.2);
}
.activity-item:last-child {
  border-bottom: none;
}
.activity-when {
  font-size: 13px;
  white-space: nowrap;
}
.activity-msg {
  font-family: var(--font-mono);
  font-size: 13px;
}
.activity-campaign {
  font-size: 13px;
  opacity: 0.85;
}
.activity-detail {
  font-size: 13px;
  opacity: 0.75;
}
/* Unsubscribe-reason panel (GAP-32). */
.reason-hint {
  margin: 0 0 12px;
  font-size: 13px;
  opacity: 0.75;
}
.reason-list-title {
  margin: 16px 0 8px;
  font-size: 14px;
}
</style>
