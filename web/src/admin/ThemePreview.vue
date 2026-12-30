<script setup lang="ts">
import { ref } from 'vue'
import { themeStyle } from '../themes/appearance'
import type { Theme } from '../themes/validate'
import BrandMark from '../ui/BrandMark.vue'
import Card from '../ui/Card.vue'
import HintIcon from '../ui/HintIcon.vue'
import Icon from '../ui/Icon.vue'
import PageHeader from '../ui/PageHeader.vue'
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
const swatches = {
  background: '页面背景', surface: '卡片背景', 'surface-subtle': '次级背景', border: '边框',
  'brand-primary': '品牌主色', 'brand-navy': '品牌深色', 'text-primary': '正文', 'text-secondary': '次要文字',
  success: '成功', warning: '警告', danger: '危险', info: '信息',
}
const layoutTokens = {
  'radius-card': '卡片圆角', 'radius-control': '控件圆角', 'space-md': '中间距', 'space-lg': '大间距',
}
const page = ref(2)
</script>

<template>
  <div class="page stack">
    <PageHeader title="主题预览">
      <template #actions>
        <Segments v-model="scheme" label="预览模式" :options="[{ value: 'light', label: '浅色' }, { value: 'dark', label: '深色' }]" />
        <PillButton variant="secondary" @click="$emit('exit')">退出预览</PillButton>
      </template>
    </PageHeader>

    <div class="bento-grid">
      <Card class="span-12">
        <template #title>
          <Icon name="monitor" module />实时预览
          <HintIcon label="预览说明" text="预览使用样例数据，不会提交操作或更改站点外观。" />
        </template>
        <div class="form-grid">
          <label class="full">页面样例
            <select v-model="page"><option v-for="(sample, i) in samples" :key="i" :value="i">{{ sample[0] }}</option></select>
          </label>
        </div>
        <section :style="themeStyle(theme, scheme)" class="preview stack" aria-label="主题预览" inert>
          <h2 class="row">
            <BrandMark :style="{ colorScheme: scheme }" />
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
      </Card>
      <Card class="span-12">
        <template #title><Icon name="sliders" module />主题参数</template>
        <ul class="swatches">
          <li v-for="(label, key) in swatches" :key="key">
            <span class="dot" :style="{ backgroundColor: theme[scheme][key] }" aria-hidden="true" />
            <span>{{ label }}</span>
            <span class="mono secondary">{{ theme[scheme][key] }}</span>
          </li>
        </ul>
        <div class="layout-tokens">
          <div v-for="(label, key) in layoutTokens" :key="key" class="row spread">
            <span>{{ label }}</span>
            <span class="mono secondary">{{ theme.layout[key] != null ? theme.layout[key] + ' 像素' : '默认' }}</span>
          </div>
        </div>
      </Card>
    </div>
  </div>
</template>

<style scoped>
.swatches {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: var(--space-xs);
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 180px), 1fr));
}
.swatches li {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  align-items: center;
  gap: var(--space-xxs) var(--space-sm);
  padding: var(--space-sm);
  font: var(--label);
  border: var(--line) solid var(--border);
  border-radius: var(--radius-small);
  background: var(--surface-subtle);
}
.dot {
  grid-row: span 2;
  width: 24px;
  height: 24px;
  border-radius: var(--radius-small);
  border: var(--line) solid var(--border);
}
.layout-tokens {
  display: grid;
  gap: var(--space-sm);
  padding-top: var(--space-sm);
  border-top: var(--line) solid var(--divider);
  font: var(--body-small);
}
.preview {
  padding: var(--card-padding);
  border-radius: var(--radius-card);
  background-color: var(--background);
  color: var(--text-primary);
  border: var(--line) solid var(--border);
}
.input {
  display: flex;
  align-items: center;
  min-height: var(--control-height);
  padding-inline: var(--field-padding);
  background: var(--well);
  border-radius: var(--radius-control);
}
.chart { display: flex; gap: var(--space-sm); align-items: end }
.chart i { background: var(--chart-bar); flex: 1; border-radius: var(--radius-small) }
.paper .chart i { background: var(--chart-paper) }
</style>
