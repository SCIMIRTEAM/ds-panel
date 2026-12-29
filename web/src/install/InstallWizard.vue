<script setup lang="ts">
import { nextTick, onMounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import SetupSteps from './SetupSteps.vue'
import CheckList from './CheckList.vue'
import * as api from './api'

const phase = ref<api.Status['phase'] | 'waiting' | 'error'>('waiting')
const code = ref('')
const message = ref('')
const busy = ref(false)
const checks = ref<api.Check[]>([])
const field = ref<InstanceType<typeof Field>>()
const title = ref<HTMLElement>()
let csrf = ''
const step = ref(1)
const external = ref(false)
const origin = ref('')
const labels = ['验证安装码', '环境检测', '数据库', '站点设置', '确认安装']

const unavailable = {
  closed: ['安装入口未开启', '首次安装需由本机操作者确认数据目录为空，再执行 ds-panel init。'],
  consumed: ['安装码已使用', '当前浏览器没有有效安装会话。请由本机操作者执行 ds-panel reissue-code，然后刷新状态。'],
  expired: ['安装码已过期', '请由本机操作者检查系统时间并执行 ds-panel reissue-code，然后刷新状态。'],
  error: ['无法读取引导状态', '请检查服务是否已启动，并通过本机回环地址或可信 HTTPS 入口访问。'],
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
        case 'state_read_only': message.value = '无法写入引导状态。请恢复数据卷和 state 目录的写权限后刷新状态。'; break
        case 'invalid_code': message.value = '安装码无效、已使用或已过期。请核对安装码，必要时在本机重新签发。'; break
        default: message.value = '验证失败，请检查访问地址并重试。'
      }
    } else {
      message.value = '未收到验证结果，请刷新状态确认是否已领取。'
    }
  } finally {
    busy.value = false
  }
  await nextTick()
  if (message.value) field.value?.focus()
  else if (submit) title.value?.focus()
  if (phase.value === 'checking') await runChecks()
}

onMounted(() => {
  document.title = '安装向导 · DS-Panel'
  update()
})
</script>

<template>
  <main class="wizard stack">
    <header class="wizard-head stack">
      <div class="heading row">
        <h1 ref="title" tabindex="-1">安装向导</h1>
        <span class="step secondary">0{{ step }} / 05</span>
      </div>
      <ol v-if="!(phase === 'checking' && step >= 3)" class="stepper" aria-label="安装进度">
        <li v-for="(label, i) in labels" :key="label" :aria-current="step === i + 1 ? 'step' : undefined"
          :class="{ done: step > i + 1, current: step === i + 1 }">
          <span class="bar" aria-hidden="true"></span>
          <span class="node" aria-hidden="true">
            <Icon v-if="step > i + 1" name="check" :size="14" />
            <template v-else>{{ i + 1 }}</template>
          </span>
          <span class="label">{{ label }}</span>
        </li>
      </ol>
      <p v-if="!(phase === 'checking' && step >= 3)" class="mobile-step" aria-hidden="true">
        第 {{ step }} 步 · {{ labels[step - 1] }}
      </p>
    </header>

    <Card v-if="phase === 'waiting'"><LoadState state="loading" /></Card>
    <template v-else-if="phase === 'ready'">
      <Card paper class="intro">
        <div class="stack">
          <h2>领取安装权</h2>
          <p>在服务主机的终端获取一次性安装码。安装码自签发起 15 分钟内有效。</p>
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
          <PillButton type="submit" size="large" icon="arrow" :loading="busy" :disabled="!code.trim()">
            验证并检测环境
          </PillButton>
        </form>
      </Card>
      <div class="help row secondary">
        <span>安装码过期时，在本机执行 <code>ds-panel reissue-code</code>。</span>
        <PillButton variant="ghost" size="small" :disabled="busy" @click="update()">刷新状态</PillButton>
      </div>
    </template>
    <template v-else-if="phase === 'checking'">
      <SetupSteps v-if="step >= 3" v-model:step="step" :external="external" :origin="origin" :csrf="csrf" />
      <template v-else>
        <div class="heading row">
          <p class="secondary">仅检测当前环境，不写入业务数据。</p>
          <PillButton icon="refresh" :loading="busy" @click="runChecks">重新检测</PillButton>
        </div>
        <p v-if="message" class="error" role="alert">{{ message }}</p>
        <Card v-if="busy && !checks.length"><LoadState state="loading" /></Card>
        <CheckList v-if="checks.length" :checks="checks" :aria-busy="busy" />
        <PillButton v-if="checks.length" size="large" icon="arrow"
          :disabled="busy || !!message || checks.some(item => item.status === 'block')" @click="step = 3">
          配置数据库
        </PillButton>
      </template>
    </template>
    <Card v-else>
      <template #title><Icon name="alert" module />{{ unavailable[phase][0] }}</template>
      <p class="secondary">{{ unavailable[phase][1] }}</p>
      <PillButton icon="refresh" :loading="busy" @click="update()">刷新状态</PillButton>
    </Card>
  </main>
</template>

<style scoped>
.wizard {
  width: min(100%, 880px);
  margin: clamp(16px, 5vh, 64px) auto 0;
  padding-bottom: var(--space-xxxl);
}
.wizard-head { gap: var(--space-md) }
.heading, .help { justify-content: space-between }
.step { font: var(--code) }
.stepper {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: var(--space-sm);
  list-style: none;
  margin: 0;
  padding: 0;
}
.stepper li {
  position: relative;
  display: grid;
  justify-items: center;
  gap: 8px;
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
.wizard .intro h2 { font: var(--app-bar-title) }
.wizard .intro p { color: var(--paper-secondary); max-width: 26em }
.help { font: var(--body-small) }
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
