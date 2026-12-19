<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed, ref } from 'vue';
import { RouterLink } from 'vue-router';
import { minute } from '../lib/time';
import type { GroupView } from '../model';
import AppIcon from './AppIcon.vue';
import GroupTile from './GroupTile.vue';

// The groups in their order, which is the order they are matched in. The
// order changes by dragging a tile, by the arrow keys on its handle, or by
// the buttons to move it up and down, which need neither dragging nor a
// keyboard; every move is announced. The board only proposes the new order:
// the caller saves it and passes the groups back.
const props = defineProps<{ groups: GroupView[]; busy?: boolean }>();

const emit = defineEmits<{
  reorder: [ids: number[]];
  start: [id: number];
  stop: [id: number];
  // Deletes the captured requests of the group; the group stays.
  empty: [id: number];
  remove: [id: number];
  // While a tile is dragged, the caller holds back new data, so that the
  // tiles do not move under the pointer.
  dragging: [active: boolean];
}>();

const announcement = ref('');
const dragging = ref<number | null>(null);
const over = ref<number | null>(null);
const handles = new Map<number, HTMLButtonElement>();
const emptyButtons = new Map<number, HTMLButtonElement>();

// After emptying, the button that asked has the focus again: the dialog
// that held it is gone.
defineExpose({ focusEmpty: (id: number) => emptyButtons.get(id)?.focus() });

// Handles are kept by group, so that the moved group's handle is found
// after the list rendered in its new order.
function setHandle(el: unknown, id: number) {
  if (el instanceof HTMLButtonElement) handles.set(id, el);
  else handles.delete(id);
}

function setEmpty(el: unknown, id: number) {
  if (el instanceof HTMLButtonElement) emptyButtons.set(id, el);
  else emptyButtons.delete(id);
}

// Deleting requests does not free room in a capture window, so a group can
// have recorded more than it stores; the facts say both.
function stored(g: GroupView): string {
  if (g.captured !== null && g.captured > g.stored) return `${g.captured} recorded in the ${g.windowStarted ? '' : 'last '}window, ${g.stored} stored`;
  return `${g.stored} stored`;
}

const ids = computed(() => props.groups.map((g) => g.id));

// One button starts and stops, so that the focus stays on it when the state
// changes. While a change is on its way, buttons say so and do nothing; they
// are not disabled, because a disabled button loses the focus.
function toggle(g: GroupView) {
  if (props.busy) return;
  if (g.state === 'running') emit('stop', g.id);
  else emit('start', g.id);
}

function move(from: number, to: number, focus: boolean) {
  if (props.busy || to < 0 || to >= props.groups.length || from === to) return;
  const next = [...ids.value];
  const [id] = next.splice(from, 1);
  const g = props.groups[from];
  if (id === undefined || g === undefined) return;
  next.splice(to, 0, id);
  announcement.value = `${g.pathPrefix} moved to position ${to + 1} of ${next.length}.`;
  emit('reorder', next);
  // The list renders again with the new order. The handle of the moved
  // group keeps the focus; a button to move it that is now at an end and
  // disabled hands the focus to the handle.
  requestAnimationFrame(() => {
    const active = document.activeElement;
    if (focus || (active instanceof HTMLButtonElement && active.disabled) || active === document.body) handles.get(id)?.focus();
  });
}

function onKey(event: KeyboardEvent, index: number) {
  const step = { ArrowUp: -1, ArrowLeft: -1, ArrowDown: 1, ArrowRight: 1 }[event.key];
  if (step === undefined) return;
  event.preventDefault();
  move(index, index + step, true);
}

function onDragStart(event: DragEvent, index: number) {
  if (props.busy) {
    event.preventDefault();
    return;
  }
  dragging.value = index;
  event.dataTransfer?.setData('text/plain', String(props.groups[index]?.id ?? ''));
  if (event.dataTransfer) event.dataTransfer.effectAllowed = 'move';
  emit('dragging', true);
}

function onDragEnd() {
  if (dragging.value === null) return;
  dragging.value = null;
  over.value = null;
  emit('dragging', false);
}

function onDrop(index: number) {
  if (dragging.value !== null) move(dragging.value, index, false);
  onDragEnd();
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
        :draggable="busy ? 'false' : 'true'"
        @dragstart="onDragStart($event, i)"
        @dragend="onDragEnd"
        @dragover.prevent="dragging !== null && (over = i)"
        @dragleave="over === i && (over = null)"
        @drop.prevent="onDrop(i)"
      >
        <GroupTile
          :group="g"
          large
        >
          <template #handle>
            <button
              :ref="(el) => setHandle(el, g.id)"
              type="button"
              class="board__handle"
              :aria-label="`Move ${g.pathPrefix}, position ${i + 1} of ${groups.length}`"
              aria-describedby="order-help"
              :aria-disabled="busy ? 'true' : undefined"
              @keydown="onKey($event, i)"
            >
              <AppIcon name="grip" />
            </button>
            <span
              class="board__position"
              aria-hidden="true"
            >{{ i + 1 }}</span>
          </template>
          <template #aside>
            <span class="board__moves">
              <button
                type="button"
                class="board__move"
                :aria-label="`Move ${g.pathPrefix} up`"
                :disabled="i === 0"
                :aria-disabled="busy ? 'true' : undefined"
                @click="move(i, i - 1, false)"
              >
                <AppIcon name="up" />
              </button>
              <button
                type="button"
                class="board__move"
                :aria-label="`Move ${g.pathPrefix} down`"
                :disabled="i === groups.length - 1"
                :aria-disabled="busy ? 'true' : undefined"
                @click="move(i, i + 1, false)"
              >
                <AppIcon name="down" />
              </button>
            </span>
          </template>
          <span class="board__facts">
            <span>{{ stored(g) }}</span>
            <span>{{ dropped(g) }} not recorded</span>
            <span
              v-if="g.windowStarted"
              class="board__since"
            >window since {{ minute(g.windowStarted) }}</span>
          </span>
          <span class="board__actions">
            <button
              type="button"
              class="button"
              :class="{ 'button--waiting': busy }"
              :aria-label="`${g.state === 'running' ? 'Stop' : 'Start'} ${g.pathPrefix}`"
              :aria-disabled="busy ? 'true' : undefined"
              @click="toggle(g)"
            >
              <AppIcon :name="g.state === 'running' ? 'stop' : 'play'" />{{ g.state === 'running' ? 'Stop' : 'Start' }}
            </button>
            <RouterLink
              class="button"
              :to="{ name: 'group', params: { id: String(g.id) } }"
              :aria-label="`Edit ${g.pathPrefix}`"
            ><AppIcon name="edit" />Edit</RouterLink>
            <button
              :ref="(el) => setEmpty(el, g.id)"
              type="button"
              class="button"
              :class="{ 'button--waiting': busy }"
              :aria-label="`Empty ${g.pathPrefix}`"
              :aria-disabled="busy || g.stored === 0 ? 'true' : undefined"
              :title="g.stored === 0 ? 'Nothing is stored.' : undefined"
              @click="!busy && g.stored > 0 && emit('empty', g.id)"
            >
              Empty
            </button>
            <button
              type="button"
              class="button board__remove"
              :class="{ 'button--waiting': busy }"
              :aria-label="`Delete ${g.pathPrefix}`"
              :aria-disabled="busy ? 'true' : undefined"
              @click="!busy && emit('remove', g.id)"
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
  flex-wrap: wrap;
  gap: 0 var(--space-4);
  font-size: var(--size-small);
}

.board__since {
  flex-basis: 100%;
}

/* Stacked, so that the name keeps the width of the tile. */
.board__moves {
  display: flex;
  flex: none;
  flex-direction: column;
  gap: var(--space-1);
  margin: calc(-1 * var(--space-1)) calc(-1 * var(--space-1)) 0 0;
}

.board__move {
  display: grid;
  place-items: center;
  width: 1.75rem;
  height: 1.75rem;
  padding: 0;
  border: 1.5px solid currentColor;
  background: transparent;
}

.board__move:hover:not(:disabled) {
  background: color-mix(in srgb, currentColor 14%, transparent);
}

.board__move:disabled {
  opacity: 0.35;
  cursor: not-allowed;
}

.board__move[aria-disabled='true'],
.board__handle[aria-disabled='true'] {
  opacity: 0.45;
  cursor: progress;
}

.board__move svg {
  width: 0.875rem;
  height: 0.875rem;
}

.board__actions .button {
  text-decoration: none;
}

.board__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}

/* Narrower than elsewhere, so that the four stand in one row. */
.board__actions .button {
  padding: 0 var(--space-2);
}

.board__actions .board__remove {
  margin-left: auto;
  padding: 0 var(--space-3);
}
</style>
