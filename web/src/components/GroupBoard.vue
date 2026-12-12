<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed, ref } from 'vue';
import type { GroupView } from '../model';
import AppIcon from './AppIcon.vue';
import GroupTile from './GroupTile.vue';

// The groups in their order, which is the order they are matched in. The
// order changes by dragging a tile or, with the keyboard, by the arrow keys
// on its handle; every move is announced. The board only proposes the new
// order: the caller saves it and passes the groups back.
const props = defineProps<{ groups: GroupView[]; busy?: boolean }>();

const emit = defineEmits<{
  reorder: [ids: number[]];
  start: [id: number];
  stop: [id: number];
  edit: [id: number];
  remove: [id: number];
}>();

const announcement = ref('');
const dragging = ref<number | null>(null);
const over = ref<number | null>(null);
const handles: (HTMLButtonElement | null)[] = [];

function setHandle(el: unknown, index: number) {
  handles[index] = el instanceof HTMLButtonElement ? el : null;
}

const ids = computed(() => props.groups.map((g) => g.id));

function move(from: number, to: number, focus: boolean) {
  if (to < 0 || to >= props.groups.length || from === to) return;
  const next = [...ids.value];
  const [id] = next.splice(from, 1);
  const g = props.groups[from];
  if (id === undefined || g === undefined) return;
  next.splice(to, 0, id);
  announcement.value = `${g.pathPrefix} moved to position ${to + 1} of ${next.length}.`;
  emit('reorder', next);
  if (focus) {
    // The list renders again with the new order; the handle of the moved
    // group keeps the focus.
    requestAnimationFrame(() => handles[to]?.focus());
  }
}

function onKey(event: KeyboardEvent, index: number) {
  const step = { ArrowUp: -1, ArrowLeft: -1, ArrowDown: 1, ArrowRight: 1 }[event.key];
  if (step === undefined) return;
  event.preventDefault();
  move(index, index + step, true);
}

function onDragStart(event: DragEvent, index: number) {
  dragging.value = index;
  event.dataTransfer?.setData('text/plain', String(props.groups[index]?.id ?? ''));
  if (event.dataTransfer) event.dataTransfer.effectAllowed = 'move';
}

function onDrop(index: number) {
  if (dragging.value !== null) move(dragging.value, index, false);
  dragging.value = null;
  over.value = null;
}

function dropped(g: GroupView) {
  return g.notRecorded.reduce((n, r) => n + r.count, 0);
}
</script>

<template>
  <div class="board">
    <p
      id="order-help"
      class="visually-hidden"
    >
      Use the arrow keys to move the group. The first matching group takes a request.
    </p>
    <ol class="board__list">
      <li
        v-for="(g, i) in groups"
        :key="g.id"
        class="board__item"
        :class="{ 'board__item--dragging': dragging === i, 'board__item--over': over === i && dragging !== i }"
        draggable="true"
        @dragstart="onDragStart($event, i)"
        @dragend="dragging = null; over = null"
        @dragover.prevent="over = i"
        @dragleave="over === i && (over = null)"
        @drop.prevent="onDrop(i)"
      >
        <GroupTile
          :group="g"
          large
        >
          <template #handle>
            <button
              :ref="(el) => setHandle(el, i)"
              type="button"
              class="board__handle"
              :aria-label="`Move ${g.pathPrefix}, position ${i + 1} of ${groups.length}`"
              aria-describedby="order-help"
              :disabled="busy"
              @keydown="onKey($event, i)"
            >
              <AppIcon name="grip" />
            </button>
            <span
              class="board__position"
              aria-hidden="true"
            >{{ i + 1 }}</span>
          </template>
          <span class="board__facts">
            <span>{{ g.stored }} stored</span>
            <span>{{ dropped(g) }} not recorded</span>
          </span>
          <span class="board__actions">
            <button
              v-if="g.state === 'running'"
              type="button"
              class="button"
              :disabled="busy"
              @click="emit('stop', g.id)"
            >
              <AppIcon name="stop" />Stop
            </button>
            <button
              v-else
              type="button"
              class="button"
              :disabled="busy"
              @click="emit('start', g.id)"
            >
              <AppIcon name="play" />Start
            </button>
            <button
              type="button"
              class="button"
              :disabled="busy"
              @click="emit('edit', g.id)"
            ><AppIcon name="edit" />Edit</button>
            <button
              type="button"
              class="button board__remove"
              :aria-label="`Delete ${g.pathPrefix}`"
              :disabled="busy"
              @click="emit('remove', g.id)"
            >
              <AppIcon name="trash" />
            </button>
          </span>
        </GroupTile>
      </li>
    </ol>
    <p
      class="visually-hidden"
      aria-live="polite"
    >
      {{ announcement }}
    </p>
  </div>
</template>

<style scoped>
.board__list {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(17rem, 1fr));
  gap: var(--space-3);
}

.board__item {
  position: relative;
  transition: opacity 160ms var(--ease-out), transform 160ms var(--ease-out);
}

.board__item--dragging {
  opacity: 0.4;
}

.board__item--over {
  transform: translateX(var(--space-2));
}

.board__item--over::before {
  content: '';
  position: absolute;
  inset: 0 auto 0 calc(-1 * var(--space-2) - 2px);
  width: 3px;
  background: var(--ink);
}

.board__handle {
  display: grid;
  place-items: center;
  width: 2rem;
  height: 2rem;
  margin: calc(-1 * var(--space-1)) 0 0 calc(-1 * var(--space-1));
  padding: 0;
  border: 1.5px solid currentColor;
  background: transparent;
  cursor: grab;
}

.board__position {
  min-width: 1.25rem;
  font-weight: 800;
  line-height: 1.6;
}

.board__facts {
  display: flex;
  gap: var(--space-4);
  font-size: var(--size-small);
}

.board__actions {
  display: flex;
  gap: var(--space-2);
}

.board__remove {
  margin-left: auto;
  padding: 0 var(--space-3);
}
</style>
