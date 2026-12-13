<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed } from 'vue';
import type { GroupView } from '../model';
import AppIcon from './AppIcon.vue';
import GroupTile from './GroupTile.vue';

// The band above the request list: every group in its order, each a filter
// with a button to start or stop it, and one tile with the requests that
// were not recorded. The button sits beside the tile, not in it, because a
// button cannot hold another.
const props = defineProps<{
  groups: GroupView[];
  selected: number | null;
  notRecorded: number;
  // The group whose start or stop is on its way; null for none. Without
  // the handler, as on the pattern page, the band offers no button.
  busy?: number | null;
  canRun?: boolean;
}>();

const emit = defineEmits<{ select: [id: number | null]; run: [id: number, start: boolean] }>();

function run(g: GroupView) {
  if (props.busy != null) return;
  emit('run', g.id, g.state !== 'running');
}

const total = computed(() => props.groups.reduce((n, g) => n + g.notRecorded.reduce((m, r) => m + r.count, 0), 0) + props.notRecorded);

function toggle(id: number) {
  emit('select', props.selected === id ? null : id);
}
</script>

<template>
  <section
    class="band"
    aria-label="Groups"
  >
    <ol class="band__tiles">
      <li
        v-for="g in groups"
        :key="g.id"
      >
        <GroupTile
          :group="g"
          interactive
          :pressed="selected === g.id"
          @toggle="toggle(g.id)"
        />
        <button
          v-if="canRun"
          type="button"
          class="band__run"
          :class="`band__run--${g.state}`"
          :aria-label="`${g.state === 'running' ? 'Stop' : 'Start'} ${g.pathPrefix}${g.host ? ` on ${g.host}` : ''}`"
          :aria-disabled="busy != null ? 'true' : undefined"
          :title="g.state === 'running' ? 'Stop the group' : 'Start the group with a new capture window'"
          @click="run(g)"
        >
          <AppIcon :name="g.state === 'running' ? 'stop' : 'play'" />
        </button>
      </li>
    </ol>
    <div class="band__dropped">
      <span class="label">Not recorded</span>
      <span class="band__total">{{ total }}</span>
      <span class="band__hint">since start, all reasons</span>
    </div>
  </section>
</template>

<style scoped>
.band {
  display: flex;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-5);
  border-bottom: var(--rule-strong) solid var(--ink);
  overflow-x: auto;
}

.band__tiles {
  display: flex;
  gap: var(--space-2);
}

.band__tiles li {
  position: relative;
}

/* Room for the button in the corner of the tile. */
.band__tiles :deep(.tile__name) {
  padding-right: 2.25rem;
}

/* Start and stop in the corner of the tile, an outline in the colour of
   the tile's type. */
.band__run {
  position: absolute;
  top: var(--space-2);
  right: var(--space-2);
  display: grid;
  place-items: center;
  width: 2rem;
  height: 2rem;
  padding: 0;
  border: 1.5px solid currentColor;
  background: transparent;
  color: var(--on-turquoise);
  transition: background-color 120ms var(--ease-out);
}

.band__run--limit {
  color: var(--on-proof);
}

.band__run--stopped {
  color: var(--on-stopped);
}

.band__run:hover {
  background: color-mix(in srgb, currentColor 14%, transparent);
}

.band__run:focus-visible {
  outline: 2px solid currentColor;
  outline-offset: 2px;
}

.band__run[aria-disabled='true'] {
  cursor: progress;
}

.band__dropped {
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  width: 15rem;
  min-height: 6.25rem;
  margin-left: auto;
  padding: var(--space-3);
  flex: none;
  color: var(--on-plate);
  background: var(--plate);
}

.band__total {
  font-size: var(--size-display);
  font-weight: 300;
  line-height: 1;
  color: var(--plate-accent);
}

.band__hint {
  font-size: var(--size-small);
}

@media (max-width: 64rem) {
  .band {
    padding: var(--space-3);
  }
}
</style>
