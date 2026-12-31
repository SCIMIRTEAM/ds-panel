<script setup lang="ts">
import { nextTick, onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PageHeader from '../ui/PageHeader.vue'
import HintIcon from '../ui/HintIcon.vue'
import PillButton from '../ui/PillButton.vue'
import SetupSteps from './SetupSteps.vue'
import CheckList from './CheckList.vue'
import * as api from './api'
import { displaySiteName } from '../site/settings'

const phase = ref<api.Status['phase'] | 'waiting' | 'error'>('waiting')
const remoteHTTP = location.protocol === 'http:' && !/^(localhost|127\.\d+\.\d+\.\d+|\[::1\])$/i.test(location.hostname)
const code = ref('')
const message = ref('')
const busy = ref(false)
const checks = ref<api.Check[]>([])
const field = ref<InstanceType<typeof Field>>()
const title = ref<InstanceType<typeof PageHeader>>()
let csrf = ''
const step = ref(1)
const external = ref(false)
const origin = ref('')
const defaultAdminPath = ref('/admin')
const labels = ['验证安装码', '环境检测', '数据库', '域名与 HTTPS', '后台路径', '站点设置', '确认安装']

const unavailable = {
  closed: ['安装入口未开启', '确认数据目录为空后，在本机执行初始化命令。'],
  consumed: ['安装码已使用', '当前会话无效，请在本机重新签发安装码并刷新。'],
  expired: ['安装码已过期', '请检查系统时间，在本机重新签发安装码并刷新。'],
  error: ['无法读取安装状态', '请检查服务，通过本机或可信 HTTPS 地址访问。'],
}

async function runChecks() {
  if (!csrf || busy.value) return
  busy.value = true
  message.value = ''
  try {
    const result = await api.inspect(csrf)
    checks.value = result.checks
    external.value = result.external
    origin.value = result.origin
    if (result.defaultAdminPath) defaultAdminPath.value = result.defaultAdminPath
  } catch (err) {
    if (err instanceof api.InstallError && err.message === 'session_required') {
      csrf = ''
      checks.value = []
      phase.value = 'consumed'
      step.value = 1
    } else {
      message.value = '环境检测未完成，请检查服务连接后重试。'
    }
  } finally {
    busy.value = false
  }
}

async function update(submit = false) {
  const value = code.value.trim()
  if (busy.value || (submit && (!value || phase.value !== 'ready'))) return
  code.value = message.value = ''
  busy.value = true
  try {
    const state = await (submit ? api.claim(value, csrf) : api.status())
    phase.value = state.phase
    if (state.phase === 'ready') csrf = state.claimCsrf
    if (state.phase === 'checking') {
      csrf = state.csrf
      step.value = 2
    }
  } catch (err) {
    if (!submit) {
      phase.value = 'error'
    } else if (err instanceof api.InstallError) {
      switch (err.message) {
        case 'backoff': message.value = '尝试过于频繁，请稍后再试。'; break
        case 'state_read_only': message.value = '请恢复数据卷和状态目录的写权限后刷新。'; break
        case 'invalid_code': message.value = '安装码无效、已使用或已过期，请核对或重新签发。'; break
        default: message.value = '验证失败，请检查访问地址并重试。'
      }
    } else {
      message.value = '验证结果未知，请刷新状态。'
    }
  } finally {
    busy.value = false
  }
  await nextTick()
  if (message.value) field.value?.focus()
  else if (submit) title.value?.$el.focus()
  if (phase.value === 'checking') await runChecks()
}

onMounted(() => {
  document.title = '安装向导 · ' + displaySiteName()
  update()
})
</script>

<template>
  <main class="page stack wizard">
    <PageHeader ref="title" title="安装向导" tabindex="-1" aria-label="安装向导">
      <template #meta><span class="step">{{ step > labels.length ? '安装完成' : `第 ${step} / ${labels.length} 步` }}</span></template>
      <template v-if="phase === 'ready' || (phase === 'checking' && step === 2)" #actions>
        <PillButton v-if="phase === 'ready'" variant="ghost" size="small" icon="refresh" :disabled="busy" @click="update()">刷新状态</PillButton>
        <PillButton v-else variant="ghost" size="small" icon="refresh" :loading="busy" @click="runChecks">重新检测</PillButton>
      </template>
    </PageHeader>
    <p v-if="remoteHTTP" class="form-help">当前为明文 HTTP，请使用可信网络或 SSH 隧道。安装前必须绑定域名并启用 HTTPS。</p>
    <div class="stack">
      <ol class="stepper" aria-label="安装进度">
        <li v-for="(label, i) in labels" :key="label" :aria-current="step === i + 1 ? 'step' : undefined"
          :class="{ done: step > i + 1, current: step === i + 1 }">
          <span class="bar" aria-hidden="true"></span>
          <span class="node" aria-hidden="true">
            <Icon v-if="step > i + 1" name="check" :size="16" />
            <template v-else>{{ i + 1 }}</template>
          </span>
          <span class="label">{{ label }}</span>
        </li>
      </ol>
      <p class="mobile-step">
        {{ labels[step - 1] }}
      </p>
    </div>

    <Card v-if="phase === 'waiting'"><LoadState state="loading" /></Card>
    <template v-else-if="phase === 'ready'">
      <Card paper class="intro">
        <div class="stack">
          <h2>验证安装码</h2>
          <p>从主机终端获取安装码，15 分钟内有效。</p>
        </div>
        <svg aria-hidden="true" viewBox="0 0 120 88" width="120" fill="none" stroke="var(--chart-selected)"
          stroke-width="3.2" stroke-dasharray="0.01 6" stroke-linecap="round">
          <circle cx="38" cy="44" r="30" />
          <circle cx="38" cy="44" r="24" />
          <circle cx="32" cy="44" r="9.5" />
          <path d="M68 38h42v12H98v12H86V50H68M68 44h42" />
        </svg>
      </Card>
      <Card>
        <form method="post" class="stack" @submit.prevent="update(true)">
          <Field ref="field" v-model="code" type="password" label="一次性安装码" autocomplete="off"
            :readonly="busy" :error="message" placeholder="粘贴终端显示的安装码" required
            spellcheck="false" autocapitalize="off" @input="message = ''" />
          <div class="form-actions">
            <HintIcon label="安装码过期说明" text="安装码过期后，在本机执行 ds-panel reissue-code 重新签发。" />
            <PillButton type="submit" icon="arrow" :loading="busy" :disabled="!code.trim()">验证并检测环境</PillButton>
          </div>
        </form>
      </Card>
    </template>
    <template v-else-if="phase === 'checking'">
      <SetupSteps v-if="step >= 3" v-model:step="step" :external="external" :origin="origin" :csrf="csrf" :default-admin-path="defaultAdminPath" />
      <template v-else>
        <p v-if="message" class="error" role="alert">{{ message }}</p>
        <Card v-if="busy && !checks.length"><LoadState state="loading" /></Card>
        <CheckList v-if="checks.length" :checks="checks" :aria-busy="busy" />
        <div v-if="checks.length" class="form-actions">
          <PillButton icon="arrow" :disabled="busy || !!message || checks.some(item => item.status === 'block')" @click="step = 3">
            配置数据库
          </PillButton>
        </div>
      </template>
    </template>
    <Card v-else>
      <template #title><Icon name="alert" module />{{ unavailable[phase][0] }}</template>
      <p class="secondary">{{ unavailable[phase][1] }}</p>
      <code v-if="phase === 'closed'">ds-panel init</code>
      <code v-else-if="phase !== 'error'">ds-panel reissue-code</code>
      <div class="form-actions">
        <PillButton icon="refresh" :loading="busy" @click="update()">刷新状态</PillButton>
      </div>
    </Card>
  </main>
</template>

<style scoped>
.wizard {
  width: min(100%, 880px);
  margin: var(--gutter) auto 0;
  padding-bottom: calc(var(--space-xxxl) + var(--safe-bottom));
}
.step { font: var(--code) }
.stepper {
  display: grid;
  grid-template-columns: repeat(7, minmax(0, 1fr));
  gap: var(--space-sm);
  list-style: none;
  margin: 0;
  padding: 0;
}
.stepper li {
  position: relative;
  display: grid;
  justify-items: center;
  gap: var(--space-sm);
  min-width: 0;
  text-align: center;
  font: var(--label);
  color: var(--text-secondary);
}
.stepper .node {
  display: grid;
  place-items: center;
  min-width: 30px;
  min-height: 30px;
  padding: 0 8px;
  border-radius: var(--radius-pill);
  border: var(--line) solid var(--border);
  background: var(--surface);
  color: var(--text-secondary);
  font: var(--label);
}
.stepper .label { overflow-wrap: anywhere }
.stepper .bar { display: none }
.stepper li.done { color: var(--text-primary) }
.stepper li.done .node { background: var(--brand-soft); border-color: transparent; color: var(--brand-primary) }
.stepper li.current { color: var(--link); font-weight: 600 }
.stepper li.current .node { background: var(--brand-primary); border-color: var(--brand-primary); color: var(--on-primary); font-weight: 600 }
.stepper li:not(:last-child)::after {
  content: "";
  position: absolute;
  top: 14px;
  left: calc(50% + 22px);
  width: calc(100% - 44px);
  height: 2px;
  border-radius: var(--radius-pill);
  background: var(--border);
}
.stepper li.done:not(:last-child)::after { background: var(--brand-primary) }
.mobile-step { display: none; margin: 0; font: var(--label); color: var(--text-secondary) }
.wizard .intro { grid-template-columns: minmax(0, 1fr) auto; align-items: center }
.wizard .intro p { color: var(--paper-secondary); max-width: 26em }
code { font: var(--code) }
.error { color: var(--danger) }
@media (max-width: 639px) {
  .stepper {
    gap: 6px;
    padding: var(--space-sm) var(--space-md);
    background: var(--surface);
    border: var(--line) solid var(--border);
    border-radius: var(--radius-control);
  }
  .stepper li { display: block }
  .stepper .node, .stepper .label { display: none }
  .stepper .bar {
    display: block;
    width: 100%;
    min-width: 0;
    min-height: 6px;
    height: 6px;
    border-radius: var(--radius-pill);
    background: var(--border);
  }
  .stepper li.done .bar, .stepper li.current .bar { background: var(--brand-primary) }
  .stepper li::after { display: none }
  .mobile-step { display: block }
}
@media (max-width: 520px) {
  .wizard .intro { grid-template-columns: minmax(0, 1fr) }
  .wizard .intro svg { display: none }
}
</style>
