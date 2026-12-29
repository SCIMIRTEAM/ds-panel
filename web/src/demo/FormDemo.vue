<script setup lang="ts">
import { onUnmounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import Field from '../ui/Field.vue'
import Icon from '../ui/Icon.vue'
import PillButton from '../ui/PillButton.vue'
import { samples } from './samples'

const name = ref(samples.server[0].label)
const password = ref('')
const notes = ref('')
const error = ref('')
const first = ref<InstanceType<typeof Field>>()
const loading = ref(false)
const saved = ref(false)
let timer: number

function reset() {
  error.value = password.value = notes.value = ''
  name.value = samples.server[0].label
  saved.value = false
}
function submit() {
  if (loading.value) return
  if (!name.value.trim()) {
    error.value = '请填写实例名称。'
    first.value?.focus()
    return
  }
  loading.value = true
  saved.value = false
  timer = window.setTimeout(() => {
    loading.value = false
    password.value = ''
    saved.value = true
  }, 1250)
}
onUnmounted(() => clearTimeout(timer))
</script>

<template>
  <Card>
    <template #title><Icon name="sliders" module />表单控件</template>
    <template #action>
      <PillButton icon="refresh" size="small" variant="ghost" :disabled="loading" @click="reset">重置</PillButton>
    </template>
    <form class="stack" @submit.prevent="submit" @input="saved = false">
      <div class="fields">
        <Field ref="first" v-model="name" label="实例名称" placeholder="填写实例名称"
          :error="error" @input="error = ''" />
        <Field v-model="password" type="password" label="密码" placeholder="仅供显示切换测试" autocomplete="off" />
      </div>
      <Field v-model="notes" type="multiline" label="备注" placeholder="输入备注内容" />
      <div class="row">
        <PillButton type="submit" :loading="loading" icon="check">保存更改</PillButton>
        <span class="secondary" role="status">{{ saved ? '演示完成，未保存输入内容。' : '' }}</span>
      </div>
    </form>
  </Card>
</template>

<style scoped>
.fields { display: grid; gap: var(--space-md); align-items: start; grid-template-columns: minmax(0, 1fr) }
@media (min-width: 1024px) {
  .fields { grid-template-columns: repeat(2, minmax(0, 1fr)) }
}
</style>
