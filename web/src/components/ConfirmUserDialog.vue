<script setup lang="ts">
import { Dialog, DialogDescription, DialogPanel, DialogTitle } from '@headlessui/vue'
import { computed } from 'vue'
import type { User } from '../api/auth'
import type { UserAction } from '../stores/users'

// 授权/撤销前的确认对话框（Headless UI Dialog：焦点陷阱、Esc 关闭、无障碍属性由其提供）。
const props = defineProps<{
  open: boolean
  action: UserAction
  user: User | null
  busy: boolean
  error: string
}>()
const emit = defineEmits<{ confirm: []; cancel: [] }>()

const verb = computed(() => (props.action === 'grant' ? '授权' : '撤销'))
const description = computed(() =>
  props.action === 'grant'
    ? '授权后该用户可以访问受保护的功能。'
    : '撤销后该用户的会话将立即失效，且无法再登录使用。',
)

// 请求进行中不允许通过 Esc 或点击遮罩关闭，避免丢失结果提示。
function onClose() {
  if (!props.busy) emit('cancel')
}
</script>

<template>
  <Dialog :open="open" class="dialog" @close="onClose">
    <div class="dialog__backdrop" aria-hidden="true" />
    <div class="dialog__container">
      <DialogPanel class="dialog__panel">
        <DialogTitle as="h2">确认{{ verb }}用户</DialogTitle>
        <DialogDescription as="p">
          即将{{ verb }}用户 <strong>{{ user?.display_name || user?.email }}</strong
          >（{{ user?.email }}）。{{ description }}
        </DialogDescription>
        <p v-if="error" class="alert" role="alert">{{ error }}</p>
        <div class="dialog__actions">
          <button class="btn" type="button" data-testid="cancel-button" :disabled="busy" @click="emit('cancel')">
            取消
          </button>
          <button
            class="btn"
            :class="action === 'revoke' ? 'btn--danger' : 'btn--primary'"
            type="button"
            data-testid="confirm-button"
            :disabled="busy"
            @click="emit('confirm')"
          >
            {{ busy ? '处理中…' : `确认${verb}` }}
          </button>
        </div>
      </DialogPanel>
    </div>
  </Dialog>
</template>