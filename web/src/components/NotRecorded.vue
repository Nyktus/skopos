<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
// Requests that were not recorded, by reason, each with what the reason
// means. Reasons the UI does not know yet are shown with their code.
defineProps<{ counts: { reason: string; count: number; group?: string }[] }>();

const meanings: Record<string, string> = {
  no_group: 'No group matched the path and host.',
  group_stopped: 'The first matching group was stopped. It does not pass requests on.',
  limit_reached: 'The first matching group had captured its limit for this window.',
  storage_full: 'The stored bytes had reached their limit.',
  queue_full: 'The queue to the store was full. Capturing never waits for the store.',
  store_error: 'The store failed to write the request. The log says why.',
  connection_limit: 'Too many connections were open; the connection was closed at once.',
  malformed: 'net/http rejected the request, and the parser of Skopos failed on it, so it could not be matched to a group.',
  incomplete: 'The connection ended or timed out before the head was complete.',
  tls_handshake: 'The TLS handshake on the HTTPS listener failed or did not finish, so no request could be read.',
};
</script>

<template>
  <dl class="dropped">
    <div
      v-for="c in counts"
      :key="`${c.reason}-${c.group ?? ''}`"
      class="dropped__row"
    >
      <dt>
        <span class="dropped__count">{{ c.count }}</span>
        <span class="dropped__reason mono">{{ c.reason }}</span>
        <span
          v-if="c.group"
          class="dropped__group"
        >{{ c.group }}</span>
      </dt>
      <dd>{{ meanings[c.reason] ?? 'A reason this version of the UI does not describe.' }}</dd>
    </div>
  </dl>
</template>

<style scoped>
.dropped {
  display: grid;
  gap: 0;
  border-top: var(--rule-strong) solid var(--ink);
  border-bottom: 1px solid var(--rule);
  background: var(--sheet);
}

.dropped__row {
  display: grid;
  grid-template-columns: minmax(14rem, 22rem) 1fr;
  gap: var(--space-4);
  align-items: baseline;
  padding: var(--space-3) var(--space-4);
  border-bottom: 1px solid var(--rule-soft);
}

.dropped__row:last-child {
  border-bottom: 0;
}

.dropped dt {
  display: flex;
  align-items: baseline;
  gap: var(--space-3);
}

.dropped__count {
  min-width: 3ch;
  font-size: var(--size-display);
  font-weight: 300;
  line-height: 1;
  text-align: right;
  color: var(--turquoise-ink);
}

.dropped__reason {
  font-weight: 700;
}

.dropped__group {
  font-size: var(--size-small);
}

.dropped__group {
  color: var(--ink-2);
}

.dropped dd {
  max-width: 65ch;
  font-size: var(--size-small);
  color: var(--ink-2);
}

@media (max-width: 48rem) {
  .dropped__row {
    grid-template-columns: 1fr;
    gap: var(--space-1);
  }
}
</style>
