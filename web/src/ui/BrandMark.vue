<script setup lang="ts">
import { computed, ref, watch } from 'vue'
// Keep same-origin URLs under the site's content security policy.
import defaultLogoLight from '../assets/logo.svg?no-inline'
import defaultLogoDark from '../assets/logo-dark.svg?no-inline'
import { scheme } from '../themes/mode'
import { siteAssetUrl, siteInfo } from '../site/settings'

const failed = ref('')
const fallback = computed(() => scheme.value === 'dark' ? defaultLogoDark : defaultLogoLight)
const src = computed(() => {
  const s = siteInfo.value
  const custom = scheme.value === 'dark'
    ? siteAssetUrl('logo-dark', s.logoDark, s.revision) || siteAssetUrl('logo-light', s.logoLight, s.revision)
    : siteAssetUrl('logo-light', s.logoLight, s.revision)
  return custom || fallback.value
})
watch(src, () => { failed.value = '' })
const current = computed(() => failed.value === src.value ? fallback.value : src.value)
</script>

<template>
  <img class="brand-mark" :src="current" width="24" height="24" alt="" @error="failed = src" />
</template>

<style scoped>
.brand-mark { display: block; flex: none; object-fit: contain }
</style>
