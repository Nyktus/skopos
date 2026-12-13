<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import type { GalleyLine } from '../model';
import { alarmKinds } from '../model';
import { pieces } from '../lib/marks';
import AppIcon from './AppIcon.vue';
import ByteText from './ByteText';
import ProofMark from './ProofMark.vue';

// The head of a request as a galley proof: each line of bytes as it arrived,
// numbered, with its line ending named, and everything Skopos noticed about
// it written in the margin beside it. A note about a part of a line marks
// exactly that part, and a leader runs from it to the note. Clicking or
// focusing a line pins it; the other views mark its bytes. The arrow keys
// move between lines, and C copies the focused line, so that copying a line
// needs no pointer.
const props = defineProps<{
  raw: Uint8Array;
  lines: GalleyLine[];
  maxChars?: number;
  // A line, counted from 0, that starts pinned, for a view that opens on it.
  initialPin?: number;
  // Places [start, end) in raw where a search term matched; framed.
  matches?: [number, number][];
}>();

const emit = defineEmits<{
  pin: [pin: { line: number; range: [number, number] } | null];
  copy: [range: [number, number], label: string];
}>();

const active = ref(props.initialPin ?? 0);
const pinned = ref<number | null>(props.initialPin ?? null);
const rows: (HTMLElement | null)[] = [];

watch(
  () => props.raw,
  () => {
    pinned.value = null;
    active.value = 0;
  },
);

// Each line is split where notes mark a part of it and where a search term
// matched. The first noted piece sends the leader to the margin.
const prepared = computed(() =>
  props.lines.map((l) => {
    const marks = l.notes.flatMap((n) => (n.range ? [n.range, ...(n.more ?? [])] : (n.more ?? [])).map((range) => ({ range, alarm: alarmKinds.includes(n.kind) })));
    let leader = false;
    const parts = pieces(l.start, l.end, marks, props.matches ?? []).map((p) => {
      const first = p.mark !== null && !leader;
      if (first) leader = true;
      return { bytes: props.raw.subarray(p.from, p.to), hit: p.mark, match: p.match, leader: first };
    });
    const alarm = l.notes.some((n) => alarmKinds.includes(n.kind));
    return { ...l, pieces: parts, alarm, wholeLine: alarm && !leader && l.terminator !== 'lf' };
  }),
);

function setRow(el: unknown, i: number) {
  rows[i] = el instanceof HTMLElement ? el : null;
}

function pin(i: number) {
  const line = props.lines[i];
  if (!line) return;
  pinned.value = i;
  active.value = i;
  emit('pin', { line: i + 1, range: [line.start, line.end] });
}

function onKey(event: KeyboardEvent, i: number) {
  if (event.key.toLowerCase() === 'c' && !event.altKey && !event.ctrlKey && !event.metaKey) {
    event.preventDefault();
    copyLine(i);
    return;
  }
  const to = { ArrowDown: i + 1, ArrowUp: i - 1, Home: 0, End: props.lines.length - 1 }[event.key];
  if (to === undefined || to < 0 || to >= props.lines.length) return;
  event.preventDefault();
  rows[to]?.focus();
}

function copyLine(i: number) {
  const line = props.lines[i];
  if (line) emit('copy', [line.start, line.end], `line ${i + 1}`);
}
</script>

<template>
  <div
    class="galley"
    role="list"
    aria-label="Request head, line by line"
  >
    <div
      v-for="(line, i) in prepared"
      :key="i"
      :ref="(el) => setRow(el, i)"
      class="galley__row"
      :class="{ 'galley__row--pinned': pinned === i }"
      role="listitem"
      aria-keyshortcuts="C"
      :aria-current="pinned === i ? 'true' : undefined"
      :tabindex="active === i ? 0 : -1"
      @keydown="onKey($event, i)"
      @focus="pin(i)"
      @click="pin(i)"
    >
      <span
        class="galley__number"
        aria-hidden="true"
      >{{ i + 1 }}</span>
      <span class="visually-hidden">Line {{ i + 1 }}:</span>
      <span class="galley__text">
        <span
          class="galley__bytes"
          :class="{ 'galley__bytes--alarm': line.wholeLine }"
        >
          <!-- The frame of a search match lies inside the underline of a
               note: the note is positioned for its leader, so a browser
               paints it over anything around it, the frame included. -->
          <component
            :is="piece.hit ? 'span' : piece.match ? 'mark' : 'span'"
            v-for="(piece, p) in line.pieces"
            :key="p"
            :class="piece.hit ? ['galley__hit', `galley__hit--${piece.hit}`, { 'galley__hit--leader': piece.leader }] : { 'byte-match': piece.match }"
          >
            <mark
              v-if="piece.hit && piece.match"
              class="byte-match"
            ><ByteText
              :bytes="piece.bytes"
              :max-chars="maxChars ?? 400"
            /></mark>
            <ByteText
              v-else
              :bytes="piece.bytes"
              :max-chars="maxChars ?? 400"
            />
          </component>
        </span>
        <span
          class="galley__ending"
          :class="{ 'galley__ending--bare': line.terminator === 'lf' }"
          :title="line.terminator === 'crlf' ? 'Line ends with CR LF' : line.terminator === 'lf' ? 'Line ends with a bare LF' : 'No line ending'"
        >{{ line.terminator === 'crlf' ? 'CRLF' : line.terminator === 'lf' ? 'LF' : '' }}</span>
        <button
          type="button"
          class="galley__copy"
          :aria-label="`Copy line ${i + 1}`"
          tabindex="-1"
          @click.stop="copyLine(i)"
        >
          <AppIcon name="copy" />
        </button>
      </span>
      <span class="galley__margin">
        <span
          v-for="(note, n) in line.notes"
          :key="n"
          class="galley__note"
          :class="{ 'galley__note--alarm': alarmKinds.includes(note.kind), 'galley__note--inner': note.inner }"
        >
          <ProofMark :kind="note.kind" />
          <span><strong>{{ note.title }}</strong> {{ note.text }}<span
            v-if="note.decoded"
            class="note-decoded"
          ><ByteText
            :bytes="note.decoded"
            :max-chars="600"
          /></span></span>
        </span>
      </span>
    </div>
  </div>
</template>

<style scoped>
.galley {
  border: 1px solid var(--rule);
  background: var(--sheet);
}

.galley__row {
  display: grid;
  grid-template-columns: 3rem minmax(0, 1fr) var(--margin-width);
  min-height: 2.125rem;
  border-bottom: 1px solid var(--rule-soft);
  cursor: default;
}

.galley__row:last-child {
  border-bottom: 0;
}

.galley__row:hover {
  background: color-mix(in srgb, var(--turquoise-wash) 55%, transparent);
}

.galley__row--pinned,
.galley__row--pinned:hover {
  background: var(--turquoise-wash);
}

.galley__row:focus-visible {
  outline-offset: -2px;
}

.galley__number {
  padding: var(--space-2) var(--space-3) 0 0;
  border-right: 1px solid var(--rule-soft);
  font-family: var(--font-mono);
  font-size: var(--size-small);
  text-align: right;
  color: var(--ink-3);
  user-select: none;
}

.galley__row--pinned .galley__number {
  font-weight: 700;
  color: var(--sheet);
  background: var(--turquoise-ink);
}

.galley__text {
  position: relative;
  padding: var(--space-2) 2.75rem var(--space-2) var(--space-4);
  font-family: var(--font-mono);
  overflow-x: clip;
}

.galley__bytes--alarm {
  text-decoration: underline;
  text-decoration-color: var(--proof);
  text-decoration-thickness: 2px;
  text-underline-offset: 0.3em;
}

/* The part a note is about: underlined in the note's ink, and the first
   one sends a leader along its baseline to the margin. */
.galley__hit {
  position: relative;
  border-bottom: 2px solid var(--turquoise-ink);
}

.galley__hit--alarm {
  border-bottom-color: var(--proof);
  background: var(--proof-wash);
}

.galley__hit--leader::after {
  content: '';
  position: absolute;
  bottom: -2px;
  left: 100%;
  width: 100vw;
  border-top: 1.5px solid currentColor;
  color: var(--turquoise-ink);
  pointer-events: none;
}

.galley__hit--alarm.galley__hit--leader::after {
  color: var(--proof);
}

.galley__ending {
  position: relative;
  z-index: 1;
  margin-left: var(--space-2);
  padding: 0 0.2em;
  font-family: var(--font-sans);
  font-size: var(--size-small);
  font-weight: 600;
  color: var(--turquoise-ink);
  background: var(--sheet);
  user-select: none;
}

.galley__row:hover .galley__ending {
  background: color-mix(in srgb, var(--turquoise-wash) 55%, var(--sheet));
}

.galley__row--pinned .galley__ending {
  background: var(--turquoise-wash);
}

.galley__ending--bare {
  padding: 0 0.3em;
  border: 1px solid var(--proof);
  color: var(--proof);
}

.galley__copy {
  position: absolute;
  top: var(--space-1);
  right: var(--space-2);
  z-index: 1;
  display: grid;
  place-items: center;
  width: 1.75rem;
  height: 1.75rem;
  padding: 0;
  border: 1px solid var(--rule);
  color: var(--ink-2);
  background: var(--sheet);
  opacity: 0;
  transition: opacity 120ms var(--ease-out);
}

.galley__row:hover .galley__copy,
.galley__row:focus-within .galley__copy,
.galley__row--pinned .galley__copy {
  opacity: 1;
}

.galley__copy:hover {
  color: var(--ink);
  border-color: var(--ink);
}

/* The margin: every note in turquoise ink; proof red only on the mark and
   the leader of a note about something that differs. The first note sits
   so that its mark meets the leader from the text. */
.galley__margin {
  display: grid;
  align-content: start;
  gap: var(--space-1);
  padding: calc(var(--space-2) + 0.75rem) var(--space-4) var(--space-2);
  border-left: 2px dashed var(--turquoise);
  font-size: var(--size-small);
  color: var(--turquoise-ink);
}

.galley__margin:empty {
  padding: 0;
}

.galley__note {
  position: relative;
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
}

.galley__note::before {
  content: '';
  position: absolute;
  top: 9px;
  left: calc(-1 * var(--space-4) - 2px);
  width: calc(var(--space-4) + 2px);
  border-top: 1.5px solid currentColor;
}

.galley__note--alarm::before {
  border-color: var(--proof);
}

.galley__note--inner {
  margin-left: var(--space-4);
}

.galley__note--inner::before {
  left: calc(-2 * var(--space-4) - 2px);
  width: calc(2 * var(--space-4) + 2px);
}

.galley__note strong {
  font-weight: 700;
}

/* Narrow: the margin moves under its line. */
@media (max-width: 64rem) {
  .galley__row {
    grid-template-columns: 2.5rem minmax(0, 1fr);
  }

  .galley__margin {
    grid-column: 2;
    border-left: 0;
    padding: 0 var(--space-4) var(--space-2);
  }

  .galley__margin:empty {
    display: none;
  }

  .galley__note::before,
  .galley__hit--leader::after {
    display: none;
  }
}
</style>
