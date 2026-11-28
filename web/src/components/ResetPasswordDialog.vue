<script setup lang="ts">
import { Dialog, DialogDescription, DialogPanel, DialogTitle } from '@headlessui/vue'
import { reactive, watch } from 'vue'
import type { User } from '../api/auth'
import { validatePassword } from '../utils/validators'

// 管理员重置用户密码的对话框：输入新密码并确认。
// 密码只存在于组件内存，提交后立即清空，不进入 store 或 Web Storage。
const props = defineProps<{
  open: boolean
  user: User | null
  busy: boolean
  error: string
}>()
const emit = defineEmits<{ confirm: [password: string]; cancel: [] }>()

const form = reactive({ password: '', confirm: '' })
const fieldErrors = reactive<{ password?: string; confirm?: string }>({})

// 每次打开时重置表单，避免残留上一次输入。
watch(
  () => props.open,
  (open) => {
    if (open) {
      form.password = ''
      form.confirm = ''
      fieldErrors.password = ''
      fieldErrors.confirm = ''
    }
  },
)

function onClose() {
  if (!props.busy) emit('cancel')
}

function submit() {
  fieldErrors.password = validatePassword(form.password)
  fieldErrors.confirm = form.confirm !== form.password ? '两次输入的密码不一致' : ''
  if (fieldErrors.password || fieldErrors.confirm) return
  const password = form.password
  form.password = ''
  form.confirm = ''
  emit('confirm', password)
}
</script>

<template>
  <Dialog :open="open" class="dialog" @close="onClose">
    <div class="dialog__backdrop" aria-hidden="true" />
    <div class="dialog__container">
      <DialogPanel class="dialog__panel">
        <DialogTitle as="h2">重置密码</DialogTitle>
        <DialogDescription as="p">
          即将重置用户 <strong>{{ user?.username || user?.display_name || user?.email }}</strong>
          的密码。重置后该用户的全部会话立即失效，需要用新密码重新登录。
        </DialogDescription>
        <form class="form" novalidate autocomplete="off" @submit.prevent="submit">
          <div class="field">
            <label for="reset-password">新密码</label>
            <input
              id="reset-password"
              v-model="form.password"
              name="reset_password"
              type="password"
              autocomplete="off"
              data-testid="reset-password-input"
            />
            <p class="field__hint">至少 12 个字符。</p>
            <p v-if="fieldErrors.password" class="field__error" data-error-for="reset_password">
              {{ fieldErrors.password }}
            </p>
          </div>
          <div class="field">
            <label for="reset-confirm">确认新密码</label>
            <input
              id="reset-confirm"
              v-model="form.confirm"
              name="reset_confirm"
              type="password"
              autocomplete="off"
              data-testid="reset-confirm-input"
            />
            <p v-if="fieldErrors.confirm" class="field__error" data-error-for="reset_confirm">
              {{ fieldErrors.confirm }}
            </p>
          </div>
        </form>
        <p v-if="error" class="alert" role="alert">{{ error }}</p>
        <div class="dialog__actions">
          <button class="btn" type="button" data-testid="cancel-button" :disabled="busy" @click="emit('cancel')">
            取消
          </button>
          <button
            class="btn btn--primary"
            type="button"
            data-testid="reset-submit"
            :disabled="busy"
            @click="submit"
          >
            {{ busy ? '处理中…' : '确认重置' }}
          </button>
        </div>
      </DialogPanel>
    </div>
  </Dialog>
</template>
