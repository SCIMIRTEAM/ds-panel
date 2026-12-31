<script setup lang="ts">
import { computed, ref, watch } from 'vue'
// Keep a same-origin URL under the site's content security policy.
import defaultLogo from '../assets/logo.svg?no-inline'
import { scheme } from '../themes/mode'
import { siteAssetUrl, siteInfo } from '../site/settings'

const failed = ref('')
const src = computed(() => {
  const s = siteInfo.value
  const custom = scheme.value === 'dark'
    ? siteAssetUrl('logo-dark', s.logoDark, s.revision) || siteAssetUrl('logo-light', s.logoLight, s.revision)
    : siteAssetUrl('logo-light', s.logoLight, s.revision)
  return custom || defaultLogo
})
watch(src, () => { failed.value = '' })
const current = computed(() => failed.value === src.value ? defaultLogo : src.value)
</script>

<template>
  <img class="brand-mark" :src="current" width="24" height="24" alt="" @error="failed = src" />
</template>

<style scoped>
.brand-mark { display: block; flex: none; object-fit: contain }
</style>
