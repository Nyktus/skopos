<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { maxDeleteIDs } from '../api/client';
import { size } from '../lib/bytes';
import { tagClass, tagInfo } from '../lib/requests';
import { clock } from '../lib/time';
import type { RequestSlip } from '../model';
import AppIcon from './AppIcon.vue';
import ByteText from './ByteText';

// The captured requests, newest first, one slip each. New arrivals wait
// behind a button instead of moving the list, so that nothing shifts while
// the analyst reads. J and K step through the slips from anywhere outside a
// text field; J on the last slip asks for older ones. With `checked`, every
// slip has a checkbox, beside its link and never inside it; X ticks the one
// that is open, and a bar at the foot offers what to do with the ticked ones.
// The bar sits at the foot, after the list, so that its appearing moves no
// slip, and the button for waiting requests stays alone at the top.
const props = defineProps<{
  requests: RequestSlip[];
  selected: string | null;
  waiting: number;
  // More are waiting than were counted.
  waitingMore?: boolean;
  // Slips that just joined the list; they arrive with a short wash of ink.
  fresh?: string[];
  // Older requests exist beyond the list; null when the list cannot tell,
  // such as on the pattern page.
  older?: boolean | null;
  loadingOlder?: boolean;
  emptyText?: string;
  // The IDs that are ticked; leave it out and the list cannot be ticked.
  checked?: string[];
  // A deletion is being asked about or on its way.
  deleteBusy?: boolean;
}>();

const emit = defineEmits<{
  select: [id: string, how: 'click' | 'key'];
  showWaiting: [];
  older: [how: 'click' | 'key'];
  // range is true when Shift was held: everything from the last one ticked.
  check: [id: string, range: boolean];
  checkAll: [];
  clear: [];
  delete: [];
}>();

const ticked = computed(() => new Set(props.checked));

// A slip shows at most three tags; the rest is "+N", with every name in its
// title and for screen readers.
const shownTags = 3;
const tagsOf = computed(() =>
  props.requests.map((r) => {
    const all = r.tags.map(tagInfo);
    const rest = all.slice(shownTags);
    return { shown: all.slice(0, shownTags), rest: rest.length, restNames: rest.map((t) => t.name).join(', '), allNames: all.map((t) => t.name).join(', ') };
  }),
);
const overLimit = computed(() => (props.checked?.length ?? 0) > maxDeleteIDs);

// The native box toggles itself on a click; the state belongs to the page,
// which may tick a range or refuse, so the box is set back to it after.
async function onCheck(event: MouseEvent, id: string) {
  const box = event.target;
  emit('check', id, event.shiftKey);
  await nextTick();
  if (box instanceof HTMLInputElement) box.checked = ticked.value.has(id);
}

// The day of each slip, in UTC like its time, and whether it starts a new
// day in the list: an analyst who returns after weeks must not take
// yesterday's 14:06 for today's.
const days = computed(() =>
  props.requests.map((r, i) => {
    const day = r.received.slice(0, 10);
    const prev = i > 0 ? props.requests[i - 1]?.received.slice(0, 10) : null;
    return day !== prev ? day : null;
  }),
);

// After the waiting requests are taken into the list, the button is gone;
// the focus goes to the newest of them instead of falling to the page.
let focusFresh = false;
function takeWaiting() {
  focusFresh = true;
  emit('showWaiting');
}
watch(
  () => props.fresh,
  async (ids) => {
    if (!focusFresh || !ids?.length) return;
    focusFresh = false;
    await nextTick();
    links.get(ids[0] ?? '')?.focus();
  },
);

const links = new Map<string, HTMLElement>();
const root = ref<HTMLElement | null>(null);

// After a deletion the link that was focused is gone: the focus goes to the
// link of the entry the page names, else to the list itself, never to the
// page body.
function focusLink(id: string | null) {
  const el = id === null ? undefined : links.get(id);
  (el ?? root.value)?.focus();
}
defineExpose({ focusLink });

// The bar goes with the selection, and the button that had the focus with it.
function clear() {
  emit('clear');
  focusLink(props.selected);
}
const router = useRouter();
const route = useRoute();

// The link of a slip keeps the query of the page, such as the group filter,
// so that a request opened in a new tab shows the same list around it.
function hrefOf(id: string): string {
  return router.resolve({ name: 'request', params: { id }, query: route.query }).href;
}

function setLink(el: unknown, id: string) {
  if (el instanceof HTMLElement) links.set(id, el);
  else links.delete(id);
}

function step(delta: number) {
  if (props.requests.length === 0) return;
  const at = props.requests.findIndex((r) => r.id === props.selected);
  if (delta > 0 && at === props.requests.length - 1) {
    if (props.older && !props.loadingOlder) emit('older', 'key');
    return;
  }
  const next = at < 0 ? 0 : Math.min(props.requests.length - 1, Math.max(0, at + delta));
  const r = props.requests[next];
  if (r && r.id !== props.selected) emit('select', r.id, 'key');
}

// The selected slip stays in sight when the keys move past the edge.
watch(
  () => props.selected,
  async (id) => {
    await nextTick();
    const el = id ? links.get(id) : undefined;
    el?.scrollIntoView?.({ block: 'nearest' });
  },
);

function onKey(event: KeyboardEvent) {
  if (event.altKey || event.ctrlKey || event.metaKey || event.defaultPrevented) return;
  // Behind an open question the list must not move or change its selection.
  if (document.querySelector('dialog[open]')) return;
  const t = event.target;
  // A box of the list keeps the focus after a click, but takes no text.
  const box = t instanceof HTMLInputElement && t.type === 'checkbox';
  if (!box && t instanceof HTMLElement && (t.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(t.tagName))) return;
  const key = event.key.toLowerCase();
  if (key === 'j') step(1);
  else if (key === 'k') step(-1);
  else if (key === 'x' && props.checked && props.selected && !event.repeat) emit('check', props.selected, false);
}

onMounted(() => window.addEventListener('keydown', onKey));
onBeforeUnmount(() => window.removeEventListener('keydown', onKey));
</script>

<template>
  <nav
    ref="root"
    class="slips"
    :class="{ 'slips--check': checked }"
    aria-label="Captured requests"
    tabindex="-1"
  >
    <button
      v-if="waiting > 0"
      type="button"
      class="slips__waiting"
      @click="takeWaiting"
    >
      {{ waiting }}{{ waitingMore ? '+' : '' }} new {{ waiting === 1 && !waitingMore ? 'request' : 'requests' }}
    </button>
    <p
      v-if="requests.length === 0"
      class="slips__empty"
    >
      {{ emptyText ?? 'No requests captured yet. Requests appear here as they arrive.' }}
    </p>
    <ol v-else>
      <li
        v-for="(r, at) in requests"
        :key="r.id"
      >
        <p
          v-if="days[at]"
          class="slips__day"
        >
          {{ days[at] }} UTC
        </p>
        <div class="slips__row">
          <input
            v-if="checked"
            type="checkbox"
            class="slips__check"
            :checked="ticked.has(r.id)"
            :aria-label="`Select request ${r.id}, ${clock(r.received)} UTC`"
            @click="onCheck($event, r.id)"
          >
          <a
            :ref="(el) => setLink(el, r.id)"
            class="slip"
            :class="{ 'slip--fresh': fresh?.includes(r.id) }"
            :href="hrefOf(r.id)"
            :aria-current="selected === r.id ? 'true' : undefined"
            @click.exact.prevent="emit('select', r.id, 'click')"
          >
            <span class="slip__meta">
              <span class="mono">{{ clock(r.received) }}</span>
              <span class="slip__group">{{ r.group }}</span>
            </span>
            <span
              v-if="r.method === null && r.target === null"
              class="slip__line slip__line--malformed"
            >Malformed request</span>
            <span
              v-else
              class="slip__line"
            >
              <span class="slip__method"><ByteText
                :bytes="r.method"
                :max-chars="16"
              /></span>
              <span class="slip__target"><ByteText
                :bytes="r.target"
                :max-chars="60"
              /></span>
            </span>
            <span class="slip__foot">
              <span class="mono">{{ size(r.size) }}</span>
              <span
                v-if="r.tags.length"
                class="slip__tags"
              >
                <span
                  v-for="t in tagsOf[at]?.shown"
                  :key="t.id"
                  class="tag-plaque"
                  :class="tagClass(t.id)"
                >{{ t.name }}</span>
                <span
                  v-if="tagsOf[at]?.rest"
                  class="slip__more"
                  :title="tagsOf[at]?.allNames"
                ><span aria-hidden="true">+{{ tagsOf[at]?.rest }}</span><span class="visually-hidden">, also {{ tagsOf[at]?.restNames }}</span></span>
              </span>
            </span>
          </a>
        </div>
      </li>
    </ol>
    <div
      v-if="requests.length > 0 && older != null"
      class="slips__end"
    >
      <button
        v-if="older"
        type="button"
        class="button"
        :aria-disabled="loadingOlder ? 'true' : undefined"
        @click="!loadingOlder && emit('older', 'click')"
      >
        {{ loadingOlder ? 'Loading older requests…' : 'Load older requests' }}
      </button>
      <p v-else>
        No older requests.
      </p>
    </div>
    <div class="slips__foot">
      <div
        v-if="checked && checked.length > 0"
        class="slips__bar"
      >
        <span
          class="slips__count"
          role="status"
        >{{ checked.length }} selected</span>
        <button
          type="button"
          class="slips__tool"
          :aria-disabled="checked.length >= requests.length ? 'true' : undefined"
          @click="checked.length < requests.length && emit('checkAll')"
        >
          Select all {{ requests.length }} loaded
        </button>
        <button
          type="button"
          class="slips__tool"
          @click="clear"
        >
          Clear
        </button>
        <button
          type="button"
          class="button button--danger"
          :aria-disabled="overLimit || deleteBusy ? 'true' : undefined"
          @click="!overLimit && !deleteBusy && emit('delete')"
        >
          <AppIcon name="trash" />Delete…
        </button>
        <p
          v-if="overLimit"
          class="slips__limit"
        >
          At most {{ maxDeleteIDs.toLocaleString('en-US') }} can be deleted at a time.
        </p>
      </div>
      <p class="slips__keys">
        <kbd>J</kbd> next · <kbd>K</kbd> previous<template v-if="checked">
          · <kbd>X</kbd> select
        </template>
      </p>
    </div>
  </nav>
</template>

<style scoped>
/* The list takes the focus only from the page, when nothing in it can, and
   does nothing with it, so it shows no frame. */
.slips:focus {
  outline: none;
}

.slips {
  display: flex;
  flex-direction: column;
  min-height: 0;
  border-right: var(--rule-strong) solid var(--ink);
  overflow-y: auto;
}

.slips ol {
  flex: none;
}

.slips__waiting {
  position: sticky;
  top: 0;
  z-index: 1;
  min-height: 2.5rem;
  border: 0;
  font-size: var(--size-small);
  font-weight: 700;
  letter-spacing: var(--tracking-label);
  text-transform: uppercase;
  color: var(--on-turquoise);
  background: var(--turquoise);
}

.slips__waiting:hover {
  box-shadow: inset 0 -3px 0 var(--on-turquoise);
}

.slips__empty {
  padding: var(--space-5);
  color: var(--ink-2);
}

.slips__day {
  padding: var(--space-2) var(--space-5) var(--space-1);
  border-bottom: 1px solid var(--rule);
  font-size: var(--size-small);
  font-weight: 600;
  letter-spacing: var(--tracking-label);
  text-transform: uppercase;
  color: var(--ink-2);
  background: var(--stock);
}

.slips__end {
  padding: var(--space-4) var(--space-5);
  font-size: var(--size-small);
  color: var(--ink-2);
}

.slips__end .button[aria-disabled='true'] {
  cursor: progress;
}

/* A layer of its own, so that the box stays below what sticks to the top and
   the foot of the list. */
.slips__row {
  position: relative;
  isolation: isolate;
}

/* The box sits in the padding of the slip, 24 by 24 px at least, so that
   ticking it never moves the text. */
.slips__check {
  position: absolute;
  top: var(--space-2);
  left: var(--space-2);
  z-index: 1;
  width: 1.5rem;
  height: 1.5rem;
  margin: 0;
  accent-color: var(--turquoise);
}

.slips--check .slip {
  padding-left: calc(var(--space-2) * 2 + 1.5rem);
}

.slip {
  display: grid;
  gap: var(--space-1);
  padding: var(--space-3) var(--space-5);
  border-bottom: 1px solid var(--rule);
  color: inherit;
  text-decoration: none;
  transition: background-color 120ms var(--ease-out);
}

.slip:hover {
  background: var(--sheet);
}

.slip:focus-visible {
  outline-offset: -3px;
}

/* The one authored motion: a new slip arrives under a turquoise wash that
   dries away, like fresh ink on a proof. */
.slip--fresh {
  animation: arrive 1600ms var(--ease-out);
}

@keyframes arrive {
  from {
    background: var(--turquoise-wash);
  }
}

.slip[aria-current='true'] {
  color: var(--on-plate);
  background: var(--plate);
}

.slip__meta {
  display: flex;
  gap: var(--space-2);
  font-size: var(--size-small);
  color: var(--ink-2);
}

.slip[aria-current='true'] .slip__meta {
  color: var(--plate-accent);
}

.slip__group {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.slip__line {
  display: flex;
  gap: var(--space-2);
  min-width: 0;
  font-family: var(--font-mono);
}

.slip__line--malformed {
  font-family: var(--font-sans);
  font-style: italic;
  font-weight: 700;
}

.slip__method {
  flex: none;
  font-weight: 700;
}

.slip__target {
  min-width: 0;
  display: -webkit-box;
  overflow: hidden;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
}

.slip__foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: var(--size-small);
  color: var(--ink-2);
}

.slip[aria-current='true'] .slip__foot {
  color: inherit;
}

/* The tags keep their own ink and wash, also on the plate of the current
   slip; the foot puts them after the size and lets them wrap. */
.slip__foot {
  gap: var(--space-2);
}

/* The size stays on one line beside however many tags. */
.slip__foot > .mono {
  flex: none;
  white-space: nowrap;
}

.slip__tags {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: var(--space-1);
  min-width: 0;
}

.slip__more {
  font-weight: 600;
}

.slips__foot {
  position: sticky;
  bottom: 0;
  margin-top: auto;
  background: var(--stock);
}

.slips__bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2) var(--space-3);
  padding: var(--space-2) var(--space-5);
  border-top: var(--rule-strong) solid var(--ink);
  font-size: var(--size-small);
}

.slips__count {
  font-weight: 700;
}

.slips__tool {
  padding: var(--space-1) 0;
  border: 0;
  font-size: var(--size-small);
  font-weight: 700;
  color: var(--turquoise-ink);
  background: none;
  text-decoration: underline;
  text-underline-offset: 0.2em;
}

.slips__tool[aria-disabled='true'] {
  color: var(--ink-2);
  text-decoration: none;
  cursor: default;
}

.slips__bar .button {
  margin-left: auto;
}

.slips__bar .button[aria-disabled='true'] {
  opacity: 0.45;
  cursor: not-allowed;
}

.slips__limit {
  flex-basis: 100%;
  font-weight: 600;
  color: var(--proof);
}

.slips__keys {
  padding: var(--space-2) var(--space-5);
  border-top: 1px solid var(--rule);
  font-size: var(--size-small);
  color: var(--ink-2);
  background: var(--stock);
}

kbd {
  display: inline-block;
  min-width: 1.4em;
  padding: 0 0.3em;
  border: 1px solid var(--ink-3);
  font-family: var(--font-mono);
  font-size: var(--size-small);
  text-align: center;
}

/* Below the desktop width the slips sit above the detail. */
@media (max-width: 64rem) {
  .slips {
    max-height: 18rem;
    border-right: 0;
    border-bottom: var(--rule-strong) solid var(--ink);
  }
}
</style>
