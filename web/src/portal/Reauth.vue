<script setup lang="ts">
import { ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import PillButton from '../ui/PillButton.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import { api, message, refresh, session } from './api'

const password = ref('')
const code = ref('')
const busy = ref(false)
const error = ref('')
async function verify() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    await api('auth/reauth', { password: password.value, code: code.value })
    await refresh()
  } catch (e) { error.value = message(e) }
  finally {
    password.value = code.value = ''
    busy.value = false
  }
}
</script>

<template>
  <Card v-if="session" class="reauth-card">
    <template #title><Icon name="shield" module />身份复核</template>
    <div v-if="session.account.recent" class="verified-box stack">
      <StatusBadge status="normal" label="已验证身份" />
      <p class="secondary">复核结果在 5 分钟内有效，更换安全凭据后需再次验证。</p>
    </div>
    <form v-else method="post" class="stack" @submit.prevent="verify">
      <p class="secondary desc">敏感操作需要再次验证身份，完成后 5 分钟内有效。</p>
      <Field v-model="password" label="当前账号密码" type="password" autocomplete="current-password" required />
      <Field v-if="session.account.mfa" v-model="code" label="动态码或恢复码" type="password" autocomplete="one-time-code" required />
      <p v-if="error" role="alert" class="alert-box">{{ error }}</p>
      <div class="action-row"><PillButton type="submit" icon="lock" :loading="busy">验证身份</PillButton></div>
    </form>
  </Card>
</template>

<style scoped>
.reauth-card { min-width: 0; align-content: start }
.verified-box {
  padding: var(--space-md) var(--space-lg);
  background: var(--success-soft);
  border-radius: var(--radius-control);
  gap: var(--space-xs);
}
.verified-box p, .desc { font: var(--body-small); line-height: 1.6 }
.alert-box { padding: var(--space-sm) var(--space-md); border-radius: var(--radius-control); background: var(--danger-soft); line-height: 1.5 }
</style>
