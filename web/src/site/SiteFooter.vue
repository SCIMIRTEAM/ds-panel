<script setup lang="ts">
import { computed } from 'vue'
import { siteInfo } from './settings'

const contacts = computed(() => [
  siteInfo.value.contactEmail && { label: '客服邮箱', value: siteInfo.value.contactEmail },
  siteInfo.value.contactQQ && { label: 'QQ群', value: siteInfo.value.contactQQ },
  siteInfo.value.contactTelegram && { label: 'Telegram', value: siteInfo.value.contactTelegram },
  siteInfo.value.contactPhone && { label: '联系电话', value: siteInfo.value.contactPhone },
].filter(Boolean) as { label: string; value: string }[])

const visible = computed(() => Boolean(
  siteInfo.value.subtitle || siteInfo.value.description || siteInfo.value.footer ||
  siteInfo.value.icp || contacts.value.length,
))
</script>

<template>
  <footer v-if="visible" class="site-footer stack">
    <p v-if="siteInfo.subtitle" class="footer-subtitle">{{ siteInfo.subtitle }}</p>
    <p v-if="siteInfo.description" class="footer-description">{{ siteInfo.description }}</p>
    <div v-if="contacts.length" class="footer-contacts row">
      <span v-for="item in contacts" :key="item.label">{{ item.label }}：{{ item.value }}</span>
    </div>
    <div class="footer-meta row">
      <span v-if="siteInfo.footer">{{ siteInfo.footer }}</span>
      <span v-if="siteInfo.icp">{{ siteInfo.icp }}</span>
    </div>
  </footer>
</template>

<style scoped>
.site-footer {
  width: min(100%, 980px);
  margin-inline: auto;
  padding: var(--space-lg) var(--space-md);
  border-top: var(--line) solid var(--border);
  color: var(--text-secondary);
  font: var(--body-small);
  text-align: center;
  align-items: center;
  gap: var(--space-xs);
}
.site-footer p { margin: 0 }
.footer-description, .footer-meta span { white-space: pre-wrap }
.footer-subtitle { color: var(--text-primary); font: var(--body-strong) }
.footer-contacts, .footer-meta { justify-content: center; gap: var(--space-sm) var(--space-lg) }
</style>
