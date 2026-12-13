<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed } from 'vue';
import { size } from '../lib/bytes';
import type { ByteMark } from '../model';

// Sixteen bytes a row: the offset, the bytes in hexadecimal in two groups of
// eight, and printable ASCII with a dot for everything else. A range from the
// galley is marked in both columns; the bytes that findings are about get a
// wash, red for the marker of an attack.
const props = defineProps<{
  bytes: Uint8Array;
  range?: [number, number] | null;
  marks?: ByteMark[];
  // Rows beyond this many bytes are not drawn; the view says so.
  maxBytes?: number;
  // What the marked range is, in words.
  label?: string;
  // The size of everything the bytes are the start of, when the view holds
  // only a part of it.
  total?: number;
  // Places [start, end) where a search term matched; framed.
  matches?: [number, number][];
}>();

const limit = computed(() => Math.min(props.bytes.length, props.maxBytes ?? 8192));

const rows = computed(() => {
  const out: { offset: string; cells: { hex: string; ascii: string; at: number }[] }[] = [];
  for (let start = 0; start < limit.value; start += 16) {
    const cells = [];
    for (let at = start; at < Math.min(start + 16, limit.value); at++) {
      const b = props.bytes[at] ?? 0;
      cells.push({
        at,
        hex: b.toString(16).padStart(2, '0'),
        ascii: b >= 0x21 && b <= 0x7e ? String.fromCharCode(b) : b === 0x20 ? ' ' : '·',
      });
    }
    out.push({ offset: start.toString(16).padStart(8, '0'), cells });
  }
  return out;
});

function marked(at: number) {
  return props.range != null && at >= props.range[0] && at < props.range[1];
}

// found holds for each byte shown 1 when a finding is about it, 2 when the
// marker of an attack is.
const found = computed(() => {
  const out = new Uint8Array(limit.value);
  for (const m of props.marks ?? []) {
    for (let at = Math.max(0, m.range[0]); at < Math.min(m.range[1], out.length); at++) {
      out[at] = Math.max(out[at] ?? 0, m.alarm ? 2 : 1);
    }
  }
  return out;
});
const hasFound = computed(() => found.value.some((f) => f > 0));

// matched holds 1 for each byte shown that a search term matched.
const matched = computed(() => {
  const out = new Uint8Array(limit.value);
  for (const m of props.matches ?? []) out.fill(1, Math.max(0, m[0]), Math.min(m[1], out.length));
  return out;
});
const hasMatch = computed(() => matched.value.some((m) => m > 0));

function foundClass(at: number, prefix: string) {
  const f = found.value[at] ?? 0;
  const match = matched.value[at] ? ' byte-match' : '';
  return (f === 2 ? `${prefix}--attack` : f === 1 ? `${prefix}--found` : '') + match;
}
</script>

<template>
  <div class="hex">
    <p class="hex__label">
      <template v-if="label && range">
        <span
          class="hex__swatch"
          aria-hidden="true"
        />Marked: {{ label }}
      </template>
      <template v-else>
        Click or focus a line in Structured to mark its bytes here.
      </template>
      <template v-if="hasFound">
        <span
          class="hex__swatch hex__swatch--found"
          aria-hidden="true"
        />Findings
        <span
          class="hex__swatch hex__swatch--attack"
          aria-hidden="true"
        />Attack markers
      </template>
      <template v-if="hasMatch">
        <span
          class="hex__swatch byte-match"
          aria-hidden="true"
        />Search matches
      </template>
    </p>
    <table class="hex__table">
      <caption class="visually-hidden">
        Bytes in hexadecimal, sixteen per row
      </caption>
      <thead class="visually-hidden">
        <tr>
          <th scope="col">
            Offset
          </th><th scope="col">
            Bytes
          </th><th scope="col">
            ASCII
          </th>
        </tr>
      </thead>
      <tbody>
        <tr
          v-for="row in rows"
          :key="row.offset"
        >
          <th
            scope="row"
            class="hex__offset"
          >
            {{ row.offset }}
          </th>
          <td class="hex__bytes">
            <span
              v-for="c in row.cells"
              :key="c.at"
              class="hex__byte"
              :class="[{ 'hex__byte--marked': marked(c.at), 'hex__byte--gap': c.at % 16 === 7 }, foundClass(c.at, 'hex__byte')]"
            >{{ c.hex }}</span>
          </td>
          <td class="hex__ascii">
            <span
              v-for="c in row.cells"
              :key="c.at"
              :class="[{ 'hex__char--marked': marked(c.at), 'hex__char--dot': c.ascii === '·' }, foundClass(c.at, 'hex__char')]"
            >{{ c.ascii }}</span>
          </td>
        </tr>
      </tbody>
    </table>
    <p
      v-if="limit < (total ?? bytes.length)"
      class="hex__more"
    >
      Showing the first {{ size(limit) }} of {{ size(total ?? bytes.length) }}. Raw has the whole head; download the body for the rest of it.
    </p>
  </div>
</template>

<style scoped>
.hex {
  border: 1px solid var(--rule);
  background: var(--sheet);
  overflow-x: auto;
}

.hex__label {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-4);
  border-bottom: 1px solid var(--rule-soft);
  font-size: var(--size-small);
  color: var(--ink-2);
}

.hex__swatch {
  width: 0.75rem;
  height: 0.75rem;
  background: var(--turquoise);
}

.hex__table {
  border-collapse: collapse;
  font-family: var(--font-mono);
}

.hex__table td,
.hex__table th {
  padding: var(--space-1) var(--space-4);
  vertical-align: top;
}

.hex__table tr:first-child > * {
  padding-top: var(--space-3);
}

.hex__offset {
  border-right: 1px solid var(--rule-soft);
  font-weight: 400;
  text-align: right;
  color: var(--ink-3);
  user-select: none;
}

.hex__bytes {
  white-space: nowrap;
}

.hex__byte {
  display: inline-block;
  width: 2.6ch;
}

.hex__byte--gap {
  margin-right: 1.2ch;
}

.hex__swatch--found {
  margin-left: var(--space-3);
  border-bottom: 2px solid var(--turquoise-ink);
  background: var(--marker-ground);
}

.hex__swatch--attack {
  border-bottom: 2px solid var(--proof);
  background: var(--proof-wash);
}

.hex__byte--found,
.hex__char--found {
  text-decoration: underline 2px var(--turquoise-ink);
  text-underline-offset: 0.25em;
  background: var(--marker-ground);
}

.hex__byte--attack,
.hex__char--attack {
  text-decoration: underline 2px var(--proof);
  text-underline-offset: 0.25em;
  background: var(--proof-wash);
}

.hex__byte--marked,
.hex__char--marked {
  color: var(--on-turquoise);
  background: var(--turquoise);
}

.hex__ascii {
  border-left: 1px solid var(--rule-soft);
  white-space: pre;
}

.hex__char--dot {
  color: var(--ink-3);
}

.hex__more {
  padding: var(--space-3) var(--space-4);
  border-top: 1px solid var(--rule-soft);
  font-size: var(--size-small);
  color: var(--ink-2);
}
</style>
