<script setup lang="ts">
import { Menu, MenuButton, MenuItem, MenuItems } from '@headlessui/vue'
import { onMounted, ref } from 'vue'
import type { User, UserStatus } from '../api/auth'
import AppLayout from '../components/AppLayout.vue'
import ConfirmUserDialog from '../components/ConfirmUserDialog.vue'
import OidcSection from './OidcSection.vue'
import ResetPasswordDialog from '../components/ResetPasswordDialog.vue'
import { useSessionStore } from '../stores/session'
import { useUsersStore, type UserAction } from '../stores/users'
import { errorMessage } from '../utils/errors'

const session = useSessionStore()
const users = useUsersStore()

const STATUS_LABEL: Record<UserStatus, string> = {
  pending: '待授权',
  active: '已授权',
  revoked: '已撤销',
}

// 对话框状态：target 非空即打开。
const target = ref<{ user: User; action: 'grant' | 'revoke' } | null>(null)
const resetTarget = ref<User | null>(null)
const busy = ref(false)
const dialogError = ref('')
const resetError = ref('')
const notice = ref('')

onMounted(() => users.load())

function isSelf(user: User) {
  return session.user?.id === user.id
}

// 授权：待授权或已撤销的用户；撤销：仅已授权用户，且不能撤销自己（避免锁死管理端）。
// 重置密码：任何用户均可（含自己，重置后会话失效需重新登录）。
function canDo(action: UserAction, user: User) {
  if (action === 'grant') return user.status !== 'active'
  if (action === 'revoke') return user.status === 'active' && !isSelf(user)
  return true // reset-password
}

// 用户展示名：优先本地用户名。
function nameOf(user: User) {
  return user.username || user.display_name || user.email
}

function ask(user: User, action: UserAction) {
  if (!canDo(action, user)) return
  dialogError.value = ''
  notice.value = ''
  if (action === 'reset-password') {
    resetError.value = ''
    resetTarget.value = user
    return
  }
  target.value = { user, action: action as 'grant' | 'revoke' }
}

function closeDialog() {
  if (!busy.value) target.value = null
}

function closeReset() {
  if (!busy.value) resetTarget.value = null
}

async function confirm() {
  if (!target.value || busy.value) return
  const { user, action } = target.value
  busy.value = true
  dialogError.value = ''
  try {
    await users.apply(action, user.id)
    notice.value = `已${action === 'grant' ? '授权' : '撤销'}用户 ${nameOf(user)}`
    target.value = null
  } catch (err) {
    dialogError.value = errorMessage(err)
  } finally {
    busy.value = false
  }
}

async function confirmReset(password: string) {
  if (!resetTarget.value || busy.value) return
  const user = resetTarget.value
  busy.value = true
  resetError.value = ''
  try {
    await users.resetPassword(user.id, password)
    notice.value = `已重置用户 ${nameOf(user)} 的密码，其会话已全部失效`
    resetTarget.value = null
  } catch (err) {
    resetError.value = errorMessage(err)
  } finally {
    busy.value = false
  }
}

function formatTime(value: string | null) {
  return value ? new Date(value).toLocaleString('zh-CN') : '从未登录'
}
</script>

<template>
  <AppLayout>
    <h1>系统</h1>
    <OidcSection />

    <h1 style="margin-top: 1.5rem">用户管理</h1>
    <p class="lead">OIDC 首次登录的用户处于待授权状态，需在此授权后才能使用；重置密码会使用户全部会话失效。</p>

    <p v-if="notice" class="notice" role="status">{{ notice }}</p>
    <p v-if="users.loadError" class="alert" role="alert">
      {{ users.loadError }}
      <button class="btn btn--small" type="button" @click="users.load()">重试</button>
    </p>
    <p v-else-if="users.loading && users.users.length === 0" class="muted">加载中…</p>

    <div v-if="users.users.length > 0" class="card table-wrap">
      <table class="table">
        <thead>
          <tr>
            <th>用户</th>
            <th>角色</th>
            <th>状态</th>
            <th>最近登录</th>
            <th class="table__actions"><span class="sr-only">操作</span></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="user in users.users" :key="user.id" :data-testid="`user-row-${user.id}`">
            <td>
              <div class="user__name">{{ nameOf(user) }}</div>
              <div class="muted">{{ user.email }}</div>
            </td>
            <td>{{ user.is_admin ? '管理员' : '成员' }}</td>
            <td>
              <span class="badge" :class="`badge--${user.status}`">{{ STATUS_LABEL[user.status] }}</span>
            </td>
            <td>{{ formatTime(user.last_login_at) }}</td>
            <td class="table__actions">
              <Menu as="div" class="menu">
                <MenuButton
                  class="btn btn--small"
                  data-testid="row-menu-button"
                  :aria-label="`${nameOf(user)} 的操作`"
                >
                  操作 ▾
                </MenuButton>
                <MenuItems class="menu__items">
                  <MenuItem v-slot="{ active, disabled }" :disabled="!canDo('grant', user)" @click="ask(user, 'grant')">
                    <button type="button" class="menu__item" :class="{ 'menu__item--active': active, 'menu__item--disabled': disabled }">
                      授权
                    </button>
                  </MenuItem>
                  <MenuItem v-slot="{ active, disabled }" :disabled="!canDo('revoke', user)" @click="ask(user, 'revoke')">
                    <button type="button" class="menu__item menu__item--danger" :class="{ 'menu__item--active': active, 'menu__item--disabled': disabled }">
                      撤销
                    </button>
                  </MenuItem>
                  <MenuItem v-slot="{ active }" @click="ask(user, 'reset-password')">
                    <button type="button" class="menu__item" :class="{ 'menu__item--active': active }">
                      重置密码
                    </button>
                  </MenuItem>
                </MenuItems>
              </Menu>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <ConfirmUserDialog
      :open="target !== null"
      :action="target?.action ?? 'grant'"
      :user="target?.user ?? null"
      :busy="busy"
      :error="dialogError"
      @confirm="confirm"
      @cancel="closeDialog"
    />

    <ResetPasswordDialog
      :open="resetTarget !== null"
      :user="resetTarget"
      :busy="busy"
      :error="resetError"
      @confirm="confirmReset"
      @cancel="closeReset"
    />
  </AppLayout>
</template>