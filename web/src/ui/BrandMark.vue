<script setup lang="ts">
// Keep a same-origin URL under the site's content security policy.
import logo from '../assets/logo.svg?no-inline'
</script>

<template>
  <img class="brand-mark" :src="logo" width="24" height="24" alt="" />
</template>

<style scoped>
.brand-mark { display: block; flex: none; object-fit: contain }
</style>
