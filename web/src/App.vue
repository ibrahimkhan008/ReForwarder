<script setup lang="ts">
import { useNotificationStore } from './stores/notification'
import { useThemeStore } from './stores/theme'
import ConfirmDialog from './components/ConfirmDialog.vue'
import IconSprite from './components/icons/IconSprite.vue'

useThemeStore()
const notify = useNotificationStore()
</script>

<template>
  <div>
    <!-- Mounted once: every <use href="#id"> across the app resolves here. -->
    <IconSprite />
    <router-view />
    <ConfirmDialog />
    <div class="toast-container">
      <div
        v-for="n in notify.notifications"
        :key="n.id"
        class="toast"
        :class="`toast-${n.type}`"
        @click="notify.dismiss(n.id)"
      >
        {{ n.message }}
      </div>
    </div>
  </div>
</template>
