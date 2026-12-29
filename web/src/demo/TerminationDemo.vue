<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import Field from '../ui/Field.vue'
import PillButton from '../ui/PillButton.vue'
import Sheet from '../ui/Sheet.vue'
import { samples } from './samples'

const target = samples.server[0].label
const value = ref('')
const open = ref(false)
const finished = ref(false)
const error = computed(() => value.value && value.value !== target ? '实例名称不匹配，请核对后再输入。' : '')
watch(open, () => { value.value = '' })

function confirm() {
  if (value.value !== target) return
  finished.value = true
  open.value = false
}
</script>

<template>
  <div class="termination row">
    <div>
      <h3>终止实例</h3>
      <p class="secondary" role="status">{{ finished ? '演示已完成，未更改任何实例。' : target }}</p>
    </div>
    <PillButton variant="outline" icon="power" @click="open = true">终止实例</PillButton>
  </div>
  <Sheet v-model="open" title="确认终止实例">
    <p>即将终止「<strong>{{ target }}</strong>」。<strong class="consequence">终止后数据将无法恢复。</strong></p>
    <p class="secondary">此操作仅用于演示，不会更改真实实例。</p>
    <Field v-model="value" :label="'输入「' + target + '」确认目标'" :error="error" autocomplete="off" />
    <div class="row">
      <PillButton variant="secondary" @click="open = false">取消</PillButton>
      <PillButton variant="danger" size="large" icon="power" :disabled="value !== target" @click="confirm">
        确认终止
      </PillButton>
    </div>
  </Sheet>
</template>

<style scoped>
.termination { justify-content: space-between }
h3 { font: var(--body-strong); margin-bottom: var(--space-xs) }
.secondary { font: var(--body-small) }
.consequence { color: var(--danger) }
</style>
