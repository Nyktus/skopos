<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed } from 'vue';
import { size } from '../lib/bytes';
import type { CaptureStatus } from '../model';

// The storage figures in the header: what is stored, what is on its way to
// the store, and the limit, with a rule that fills as the store does.
const props = defineProps<{ status: CaptureStatus }>();

const share = computed(() => (props.status.limit > 0 ? Math.min(1, props.status.stored / props.status.limit) : 0));
const meterStyle = computed(() => ({ transform: `scaleX(${share.value})` }));
</script>

<template>
  <div class="status">
    <span>
      stored <strong>{{ size(status.stored) }}</strong> of {{ size(status.limit) }}
      <span v-if="status.pending !== null && status.pending > 0">· {{ size(status.pending) }} pending</span>
    </span>
    <span
      class="status__meter"
      role="meter"
      aria-label="Storage used"
      :aria-valuenow="Math.round(share * 100)"
      aria-valuemin="0"
      aria-valuemax="100"
    ><span
      class="status__fill"
      :style="meterStyle"
    /></span>
  </div>
</template>

<style scoped>
.status {
  display: grid;
  gap: 3px;
  font-size: var(--size-small);
}

.status strong {
  font-weight: 700;
}

.status__meter {
  display: block;
  height: 3px;
  background: color-mix(in srgb, var(--on-turquoise) 22%, transparent);
}

.status__fill {
  display: block;
  height: 100%;
  background: var(--on-turquoise);
  transform-origin: left;
}
</style>
