<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed } from 'vue';
import type { GroupView } from '../model';

// A group as a flat field of its state's colour: turquoise while it runs,
// proof red once it stopped at its limit, grey when stopped. The numeral is
// the capture window, captured of limit: the open one, or the last one of a
// stopped group; a group that never ran shows a dash.
const props = defineProps<{
  group: GroupView;
  // The band of the request list makes each tile a filter.
  pressed?: boolean;
  interactive?: boolean;
  large?: boolean;
}>();

defineEmits<{ toggle: [] }>();

const stateLabel = computed(() => ({ running: 'Running', stopped: 'Stopped', limit: 'Limit reached' })[props.group.state]);
const catchAll = computed(() => props.group.pathPrefix === '/' && props.group.host === '');
const accessibleName = computed(
  () =>
    `${props.group.pathPrefix}${props.group.host ? ` on ${props.group.host}` : ''}, ${stateLabel.value}, ${props.group.captured === null ? `never started, limit ${props.group.limit}` : `${props.group.captured} of ${props.group.limit} captured${props.group.state === 'running' ? '' : ' in the last window'}`}`,
);
</script>

<template>
  <component
    :is="interactive ? 'button' : 'div'"
    class="tile"
    :class="[`tile--${group.state}`, { 'tile--large': large, 'tile--pressed': pressed }]"
    :type="interactive ? 'button' : undefined"
    :aria-pressed="interactive ? (pressed ? 'true' : 'false') : undefined"
    :aria-label="interactive ? accessibleName : undefined"
    @click="interactive && $emit('toggle')"
  >
    <span class="tile__head">
      <slot name="handle" />
      <span class="tile__name">
        <span class="tile__prefix">{{ group.pathPrefix }}</span>
        <span class="tile__host">{{ group.host || 'any host' }}</span>
      </span>
      <slot name="aside" />
    </span>
    <span class="tile__foot">
      <span class="tile__count">
        <span
          v-if="group.captured === null"
          class="tile__captured"
          title="Never started"
        >–</span>
        <span
          v-else
          class="tile__captured"
        >{{ group.captured }}</span><span class="tile__limit">/{{ group.limit }}</span>
      </span>
      <span class="tile__state label">{{ stateLabel }}<template v-if="catchAll"><br>catch-all</template></span>
    </span>
    <slot />
  </component>
</template>

<style scoped>
.tile {
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  gap: var(--space-2);
  width: var(--tile-width);
  min-height: 6.25rem;
  padding: var(--space-3);
  border: 0;
  border-radius: 0;
  text-align: left;
  font: inherit;
  color: var(--on-turquoise);
  background: var(--turquoise);
}

.tile--limit {
  color: var(--on-proof);
  background: var(--proof);
}

.tile--stopped {
  color: var(--on-stopped);
  background: var(--stopped);
}

button.tile {
  cursor: pointer;
  transition: transform 160ms var(--ease-out), box-shadow 160ms var(--ease-out);
}

button.tile:hover {
  transform: translateY(-2px);
  box-shadow: var(--shadow-lift);
}

.tile--pressed,
button.tile--pressed:hover {
  box-shadow: inset 0 0 0 3px currentColor;
}

.tile__head {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
}

.tile__name {
  display: grid;
  min-width: 0;
  flex: 1;
}

.tile__prefix {
  overflow: hidden;
  font-weight: 700;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.tile__host {
  overflow: hidden;
  font-size: var(--size-small);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.tile__foot {
  display: flex;
  align-items: flex-end;
  justify-content: space-between;
  gap: var(--space-2);
}

.tile__state {
  flex: none;
  font-size: var(--size-small);
  line-height: 1.25;
  text-align: right;
}

.tile__count {
  line-height: 1;
}

.tile__captured {
  font-size: var(--size-display);
  font-weight: 300;
  letter-spacing: -0.02em;
}

.tile__limit {
  font-weight: 400;
}

.tile--large {
  width: auto;
  min-height: 12rem;
  padding: var(--space-4);
}
</style>
