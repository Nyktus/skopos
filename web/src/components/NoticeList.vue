<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import type { Notice } from '../lib/notices';
import AppIcon from './AppIcon.vue';

// The notices of a view, newest last. A live region announces each one; an
// error is proof red, because something did not happen as asked.
defineProps<{ notices: Notice[] }>();
const emit = defineEmits<{ dismiss: [id: number] }>();
</script>

<template>
  <div
    class="notices"
    aria-live="polite"
  >
    <p
      v-for="n in notices"
      :key="n.id"
      class="notice"
      :class="`notice--${n.tone}`"
    >
      <span class="notice__tone label">{{ { done: 'Done', note: 'Note', error: 'Failed' }[n.tone] }}</span>
      <span class="notice__text">{{ n.text }}</span>
      <button
        type="button"
        class="notice__close"
        :aria-label="`Dismiss: ${n.text}`"
        @click="emit('dismiss', n.id)"
      >
        <AppIcon name="close" />
      </button>
    </p>
  </div>
</template>

<style scoped>
.notices {
  display: grid;
  gap: var(--space-2);
}

.notices:empty {
  display: none;
}

.notice {
  display: flex;
  align-items: baseline;
  gap: var(--space-3);
  max-width: 70rem;
  padding: var(--space-2) var(--space-3) var(--space-2) var(--space-4);
  border: 1px solid var(--rule);
  border-left: 4px solid var(--turquoise-ink);
  background: var(--sheet);
}

.notice--error {
  border-left-color: var(--proof);
  background: var(--proof-wash);
}

.notice__tone {
  flex: none;
  color: var(--turquoise-ink);
}

.notice--error .notice__tone {
  color: var(--proof);
}

.notice__text {
  flex: 1;
  min-width: 0;
  overflow-wrap: anywhere;
}

.notice__close {
  display: grid;
  flex: none;
  place-items: center;
  align-self: center;
  width: 1.75rem;
  height: 1.75rem;
  padding: 0;
  border: 0;
  background: transparent;
}

.notice__close:hover {
  background: color-mix(in srgb, currentColor 10%, transparent);
}
</style>
