<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed } from 'vue';
import type { MarkKind } from '../model';
import { alarmKinds } from '../model';

// A proofreader's mark. The shape carries the kind, so that the mark reads
// without colour: a square for what differs, a circle for a conflict, two
// squares for a duplicate, a dashed square for something invisible, a
// dashed diamond for data that is not believed, a broken frame for a cut, a
// square with two brackets for a pattern Skopos recognized, and a triangle
// for the marker of an attack.
const props = defineProps<{ kind: MarkKind }>();

const names: Record<MarkKind, string> = {
  differs: 'Differs',
  conflict: 'Conflict',
  duplicate: 'Duplicate',
  invisible: 'Invisible characters',
  untrusted: 'Not trusted',
  cut: 'Cut short',
  recognized: 'Recognized',
  attack: 'Attack marker',
};

const name = computed(() => names[props.kind]);
const alarm = computed(() => alarmKinds.includes(props.kind));
</script>

<template>
  <svg
    class="proof-mark"
    :class="alarm ? 'proof-mark--alarm' : 'proof-mark--note'"
    viewBox="0 0 18 18"
    width="18"
    height="18"
    fill="none"
    stroke="currentColor"
    stroke-width="2"
    role="img"
    :aria-label="name"
  >
    <title>{{ name }}</title>
    <g v-if="kind === 'differs'">
      <rect
        x="1.5"
        y="1.5"
        width="15"
        height="15"
      />
      <path
        d="M5 7h8M5 11h8M11 4.5 7 13.5"
        stroke-width="1.6"
      />
    </g>
    <g v-else-if="kind === 'conflict'">
      <circle
        cx="9"
        cy="9"
        r="7.5"
      />
      <path d="M9 4.5v6" />
      <rect
        x="8"
        y="12"
        width="2"
        height="2"
        fill="currentColor"
        stroke="none"
      />
    </g>
    <g v-else-if="kind === 'duplicate'">
      <rect
        x="1.5"
        y="1.5"
        width="10"
        height="10"
      />
      <rect
        x="6.5"
        y="6.5"
        width="10"
        height="10"
      />
    </g>
    <g v-else-if="kind === 'invisible'">
      <rect
        x="1.5"
        y="1.5"
        width="15"
        height="15"
        stroke-dasharray="3 2.5"
      />
      <rect
        x="7.5"
        y="7.5"
        width="3"
        height="3"
        fill="currentColor"
        stroke="none"
      />
    </g>
    <g v-else-if="kind === 'untrusted'">
      <path
        d="M9 1.5 16.5 9 9 16.5 1.5 9z"
        stroke-dasharray="3 2.2"
      />
    </g>
    <g v-else-if="kind === 'recognized'">
      <rect
        x="1.5"
        y="1.5"
        width="15"
        height="15"
      />
      <path
        d="M7.5 5H5.5v8h2M10.5 5h2v8h-2"
        stroke-width="1.6"
      />
    </g>
    <g v-else-if="kind === 'attack'">
      <path d="M9 1.8 16.8 15.8H1.2z" />
      <path d="M9 6.5v4.5" />
      <rect
        x="8"
        y="12.2"
        width="2"
        height="2"
        fill="currentColor"
        stroke="none"
      />
    </g>
    <g v-else>
      <path d="M6 1.5H1.5v15H6M12 1.5h4.5v15H12" />
      <path d="M7.5 9h3" />
    </g>
  </svg>
</template>

<style scoped>
.proof-mark {
  display: inline-block;
  flex: none;
  vertical-align: -0.2em;
}

.proof-mark--alarm {
  color: var(--proof);
}

.proof-mark--note {
  color: var(--turquoise-ink);
}
</style>
