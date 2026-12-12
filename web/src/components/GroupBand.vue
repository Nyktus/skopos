<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed } from 'vue';
import type { GroupView } from '../model';
import GroupTile from './GroupTile.vue';

// The band above the request list: every group in its order, each a filter,
// and one tile with the requests that were not recorded.
const props = defineProps<{
  groups: GroupView[];
  selected: number | null;
  notRecorded: number;
}>();

const emit = defineEmits<{ select: [id: number | null] }>();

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
