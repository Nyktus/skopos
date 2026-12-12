<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
defineProps<{ id: string }>();
</script>

<template>
  <section class="empty">
    <h1 class="empty__title">
      Request {{ id }}
    </h1>
  </section>
</template>

<style scoped>
.empty {
  display: grid;
  gap: var(--space-2);
  padding: var(--space-7) var(--space-6);
}

.empty__title {
  font-size: var(--size-display);
  font-weight: 800;
  letter-spacing: -0.02em;
}

.empty__text {
  max-width: 65ch;
  color: var(--ink-2);
}
</style>

