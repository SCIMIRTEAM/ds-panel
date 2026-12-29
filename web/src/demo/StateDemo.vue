<script setup lang="ts">
import { onUnmounted, ref } from 'vue'
import Card from '../ui/Card.vue'
import LoadState from '../ui/LoadState.vue'
import PillButton from '../ui/PillButton.vue'
import StatusBadge from '../ui/StatusBadge.vue'
import { samples } from './samples'

defineEmits<{ tickets: [] }>()
const state = ref<'error' | 'loading' | 'done'>('error')
let timer: number
function retry() {
  state.value = 'loading'
  timer = window.setTimeout(() => { state.value = 'done' }, 1250)
}
onUnmounted(() => clearTimeout(timer))
</script>

<template>
  <Card>
    <template #title>空态</template>
    <LoadState state="empty" title="暂无工单" description="当前筛选条件下没有工单。"
      action="查看全部工单" @action="$emit('tickets')" />
  </Card>
  <Card>
    <template #title>加载中</template>
    <LoadState state="loading" />
  </Card>
  <Card>
    <template #title>加载失败</template>
    <LoadState v-if="state !== 'done'" :state="state" title="实例加载失败"
      description="连接已中断，请重试。" @retry="retry" />
    <div v-else class="stack" role="status">
      <div v-for="row in samples.server" :key="row.label" class="row">
        {{ row.label }} <StatusBadge :status="row.status" />
      </div>
      <PillButton variant="secondary" @click="state = 'error'">再次模拟失败</PillButton>
    </div>
  </Card>
</template>
