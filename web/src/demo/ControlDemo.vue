<script setup lang="ts">
import { ref } from 'vue'
import Card from '../ui/Card.vue'
import Icon from '../ui/Icon.vue'
import PillButton from '../ui/PillButton.vue'
import StatusBadge, { statuses } from '../ui/StatusBadge.vue'
import Sheet from '../ui/Sheet.vue'
import TerminationDemo from './TerminationDemo.vue'
import { samples } from './samples'

const details = ref(false)
const expanded = ref(false)
</script>

<template>
  <Card class="controls">
    <template #title><Icon name="layers" module />状态与操作</template>
    <div class="row">
      <StatusBadge v-for="(_, key) in statuses" :key="key" :status="key" />
    </div>
    <hr />
    <div class="stack">
      <h3>常用操作</h3>
      <div class="row">
        <PillButton variant="secondary" icon="server" @click="details = true">实例详情</PillButton>
        <PillButton variant="ghost" size="small" :aria-expanded="expanded" @click="expanded = !expanded">
          {{ expanded ? '收起标识' : '展开标识' }}
        </PillButton>
      </div>
      <Transition name="fade">
        <code v-if="expanded">instance-preview-A.long-identifier-for-responsive-layout.example.invalid</code>
      </Transition>
    </div>
    <hr />
    <TerminationDemo />
    <Sheet v-model="details" title="实例详情">
      <div class="row">{{ samples.server[0].label }}<StatusBadge status="normal" /></div>
      <p class="secondary">这台示例实例将在 7 天内到期。</p>
      <PillButton size="large" @click="details = false">完成</PillButton>
    </Sheet>
  </Card>
</template>

<style scoped>
.controls { align-content: space-between }
h3 { font: var(--body-strong) }
code { font: var(--code); color: var(--text-secondary) }
</style>
