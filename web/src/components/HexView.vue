<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed } from 'vue';
import { size } from '../lib/bytes';

// Sixteen bytes a row: the offset, the bytes in hexadecimal in two groups of
// eight, and printable ASCII with a dot for everything else. A range from the
// galley is marked in both columns.
const props = defineProps<{
  bytes: Uint8Array;
  range?: [number, number] | null;
  // Rows beyond this many bytes are not drawn; the view says so.
  maxBytes?: number;
  // What the marked range is, in words.
  label?: string;
  // The size of everything the bytes are the start of, when the view holds
  // only a part of it.
  total?: number;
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
              :class="{ 'hex__byte--marked': marked(c.at), 'hex__byte--gap': c.at % 16 === 7 }"
            >{{ c.hex }}</span>
          </td>
          <td class="hex__ascii">
            <span
              v-for="c in row.cells"
              :key="c.at"
              :class="{ 'hex__char--marked': marked(c.at), 'hex__char--dot': c.ascii === '·' }"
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
