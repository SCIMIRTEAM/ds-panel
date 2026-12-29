<script setup lang="ts">
import { ref } from 'vue'
import { themeStyle } from '../themes/appearance'
import type { Theme } from '../themes/validate'
import Card from '../ui/Card.vue'
import PillButton from '../ui/PillButton.vue'
import Segments from '../ui/Segments.vue'
import StatusBadge from '../ui/StatusBadge.vue'

defineProps<{ theme: Theme }>()
defineEmits<{ exit: [] }>()
const scheme = ref<'light' | 'dark'>('light')
const samples = [
  ['安装', '配置数据库', '验证并继续'], ['登录', '邮箱', '登录'], ['概览', '可用余额', '查看钱包'],
  ['商品', '云主机标准型', '获取报价'], ['订单', '应付金额', '确认付款'], ['实例', '服务器状态', '查看详情'],
  ['工单', '技术支持', '提交工单'], ['设置', '外观偏好', '保存设置'], ['后台', '订单概览', '订单管理'],
]
const page = ref(2)
</script>

<template>
  <div class="row spread">
    <Segments v-model="scheme" label="预览模式" :options="[{ value: 'light', label: '浅色' }, { value: 'dark', label: '深色' }]" />
    <PillButton variant="secondary" @click="$emit('exit')">退出预览</PillButton>
  </div>
  <label>页面样例
    <select v-model="page"><option v-for="(sample, i) in samples" :key="i" :value="i">{{ sample[0] }}</option></select>
  </label>
  <section :style="themeStyle(theme, scheme)" class="preview stack" aria-label="主题预览" inert>
    <h2 class="row">
      <svg v-if="theme.mark" width="28" height="28" viewBox="0 0 24 24">
        <path :d="theme.mark.path" :fill="theme.mark.fill" :stroke="theme.mark.stroke" />
      </svg>
      {{ samples[page][0] }}
    </h2>
    <Card :paper="page === 2">
      <template #title>{{ samples[page][1] }}</template>
      <span v-if="[2, 3, 4].includes(page)" class="amount">¥ 1,280.00</span>
      <div v-else-if="[0, 1, 6, 7].includes(page)" class="input">示例内容</div>
      <StatusBadge v-else status="normal" label="运行中" />
      <div v-if="[2, 8].includes(page)" class="chart" aria-hidden="true">
        <i v-for="(n, i) in [4, 7, 6, 8, 5, 9, 6]" :key="i" :style="{ height: n * 6 + 'px' }" />
      </div>
    </Card>
    <PillButton>{{ samples[page][2] }}</PillButton>
  </section>
  <p class="secondary small">预览只使用样例数据，不会提交操作或更改站点外观。</p>
</template>

<style scoped>
.preview { padding: var(--space-lg); border-radius: var(--radius-card); background: var(--background); color: var(--text-primary) }
.input { background: var(--well); padding: var(--space-md); border-radius: var(--radius-control) }
.chart { display: flex; gap: 6px; align-items: end }
.chart i { background: var(--chart-bar); flex: 1; border-radius: 4px }
.paper .chart i { background: var(--chart-paper) }
</style>
