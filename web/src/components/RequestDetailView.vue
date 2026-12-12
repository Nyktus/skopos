<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { clipboardText, size } from '../lib/bytes';
import { stamp } from '../lib/time';
import type { RequestDetail } from '../model';
import AppIcon from './AppIcon.vue';
import ByteText from './ByteText';
import HexView from './HexView.vue';
import ProofGalley from './ProofGalley.vue';

// One captured request: its request line as the title, where it came from,
// and four views of the same bytes. Structured is the galley with the
// margin; Raw is every byte of the head as it arrived; Hex is the head and
// body in hexadecimal; Body is the body as text.
const props = defineProps<{ request: RequestDetail }>();

type Tab = 'structured' | 'raw' | 'hex' | 'body';
const tabs: { id: Tab; label: string }[] = [
  { id: 'structured', label: 'Structured' },
  { id: 'raw', label: 'Raw' },
  { id: 'hex', label: 'Hex' },
  { id: 'body', label: 'Body' },
];

const tab = ref<Tab>(props.request.malformed ? 'raw' : 'structured');
const pinned = ref<{ line: number; range: [number, number] } | null>(null);
const copied = ref('');

// copy writes bytes of the request to the clipboard: as they are when that
// is safe, with escapes otherwise; the message says which.
async function copy(range: [number, number], label: string) {
  const { text, escaped } = clipboardText(props.request.raw.subarray(range[0], range[1]));
  try {
    await navigator.clipboard.writeText(text);
    copied.value = escaped
      ? `Copied ${label} with escapes: it holds invisible characters or invalid bytes.`
      : `Copied ${label}, ${size(range[1] - range[0])}.`;
  } catch {
    copied.value = 'The browser did not allow copying.';
  }
}
const tabButtons: (HTMLButtonElement | null)[] = [];

watch(
  () => props.request.id,
  () => {
    tab.value = props.request.malformed ? 'raw' : 'structured';
    pinned.value = null;
    copied.value = '';
  },
);

const head = computed(() => props.request.raw.subarray(0, props.request.headEnd));
const rawLines = computed(() => {
  // The raw view breaks the head where it has line feeds and nowhere else.
  const out: { bytes: Uint8Array; end: 'crlf' | 'lf' | 'none' }[] = [];
  const h = head.value;
  let start = 0;
  for (let i = 0; i < h.length; i++) {
    if (h[i] === 0x0a) {
      const cr = i > start && h[i - 1] === 0x0d;
      out.push({ bytes: h.subarray(start, cr ? i - 1 : i), end: cr ? 'crlf' : 'lf' });
      start = i + 1;
    }
  }
  if (start < h.length) out.push({ bytes: h.subarray(start), end: 'none' });
  return out;
});

function setTabButton(el: unknown, i: number) {
  tabButtons[i] = el instanceof HTMLButtonElement ? el : null;
}

function onTabKey(event: KeyboardEvent, i: number) {
  const to = { ArrowRight: i + 1, ArrowLeft: i - 1, Home: 0, End: tabs.length - 1 }[event.key];
  if (to === undefined) return;
  event.preventDefault();
  const next = (to + tabs.length) % tabs.length;
  tab.value = tabs[next]?.id ?? 'structured';
  tabButtons[next]?.focus();
}
</script>

<template>
  <article
    class="detail"
    :aria-label="`Captured request ${request.id}`"
  >
    <header class="detail__head">
      <h1 class="detail__title">
        <template v-if="request.malformed">
          Malformed request
        </template>
        <template v-else>
          <span class="detail__method"><ByteText
            :bytes="request.method"
            :max-chars="24"
          /></span>
          <span class="detail__target"><ByteText
            :bytes="request.target"
            :max-chars="160"
          /></span>
        </template>
      </h1>
      <dl class="detail__meta">
        <div>
          <dt class="visually-hidden">
            From
          </dt><dd class="mono">
            {{ request.peer }}
          </dd>
        </div>
        <div>
          <dt class="visually-hidden">
            Received
          </dt><dd>{{ stamp(request.received) }}</dd>
        </div>
        <div>
          <dt class="visually-hidden">
            Group
          </dt>
          <dd>
            {{ request.group }}<template v-if="request.window">
              · {{ request.window.captured }} of {{ request.window.limit }}
            </template>
          </dd>
        </div>
        <div>
          <dt class="visually-hidden">
            Size
          </dt><dd>head {{ size(request.headEnd) }} · body {{ size(request.body.length) }}</dd>
        </div>
      </dl>
      <div class="detail__actions">
        <button
          type="button"
          class="button"
          @click="copy([0, request.headEnd], 'the head')"
        >
          <AppIcon name="copy" />Copy head
        </button>
        <button
          type="button"
          class="button"
          :disabled="request.body.length === 0"
          @click="copy([request.headEnd, request.raw.length], 'the body')"
        >
          <AppIcon name="copy" />Copy body
        </button>
        <span
          class="detail__copied"
          role="status"
        >{{ copied }}</span>
      </div>
    </header>

    <div
      class="detail__tabs"
      role="tablist"
      aria-label="Views of the request"
    >
      <button
        v-for="(t, i) in tabs"
        :id="`tab-${t.id}`"
        :key="t.id"
        :ref="(el) => setTabButton(el, i)"
        type="button"
        role="tab"
        class="detail__tab"
        :aria-selected="tab === t.id ? 'true' : 'false'"
        :aria-controls="`panel-${t.id}`"
        :tabindex="tab === t.id ? 0 : -1"
        @click="tab = t.id"
        @keydown="onTabKey($event, i)"
      >
        {{ t.label }}
      </button>
    </div>

    <section
      :id="`panel-${tab}`"
      class="detail__panel"
      role="tabpanel"
      :aria-labelledby="`tab-${tab}`"
    >
      <template v-if="tab === 'structured'">
        <p
          v-if="request.malformed"
          class="detail__note"
        >
          The bytes did not parse as an HTTP request, so there is no structure. The raw and hex views show everything that was read.
        </p>
        <ProofGalley
          v-else
          :raw="request.raw"
          :lines="request.lines"
          :max-chars="240"
          @pin="pinned = $event"
          @copy="copy"
        />
      </template>
      <div
        v-else-if="tab === 'raw'"
        class="detail__raw"
      >
        <div
          v-for="(line, i) in rawLines"
          :key="i"
          class="detail__raw-line"
        >
          <ByteText :bytes="line.bytes" /><span
            class="detail__ending"
            :class="{ 'detail__ending--bare': line.end === 'lf' }"
          >{{
            line.end === 'crlf' ? 'CRLF' : line.end === 'lf' ? 'LF' : ''
          }}</span>
        </div>
      </div>
      <HexView
        v-else-if="tab === 'hex'"
        :bytes="request.raw"
        :range="pinned?.range ?? null"
        :label="pinned ? `Line ${pinned.line} of the head, bytes ${pinned.range[0]} to ${pinned.range[1] - 1}` : ''"
      />
      <div
        v-else
        class="detail__body"
      >
        <p
          v-if="request.body.length === 0"
          class="detail__note"
        >
          The request has no body.
        </p>
        <ByteText
          v-else
          :bytes="request.body"
          :max-chars="20000"
        />
      </div>
    </section>
  </article>
</template>

<style scoped>
.detail {
  display: flex;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
  overflow-y: auto;
}

.detail__head {
  display: grid;
  gap: var(--space-2);
  padding: var(--space-5) var(--space-6) var(--space-3);
}

.detail__title {
  display: flex;
  flex-wrap: wrap;
  gap: 0 var(--space-3);
  font-size: var(--size-display);
  font-weight: 800;
  letter-spacing: -0.02em;
  line-height: 1.15;
}

.detail__method {
  font-weight: 800;
}

.detail__target {
  min-width: 0;
  font-weight: 400;
}

.detail__actions {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin-top: var(--space-1);
}

.detail__copied {
  font-size: var(--size-small);
  color: var(--turquoise-ink);
}

.detail__meta {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1) var(--space-5);
  font-size: var(--size-small);
  color: var(--ink-2);
}

.detail__tabs {
  display: flex;
  gap: var(--space-6);
  padding: 0 var(--space-6);
  border-bottom: 1px solid var(--rule);
}

.detail__tab {
  padding: var(--space-2) 0;
  border: 0;
  background: none;
  font-size: var(--size-small);
  font-weight: 600;
  letter-spacing: var(--tracking-label);
  text-transform: uppercase;
  color: var(--ink-2);
}

.detail__tab:hover {
  color: var(--ink);
}

.detail__tab[aria-selected='true'] {
  color: var(--ink);
  box-shadow: inset 0 -4px 0 var(--turquoise);
}

.detail__panel {
  padding: var(--space-5) var(--space-6) var(--space-7);
}

.detail__raw,
.detail__body {
  padding: var(--space-4);
  border: 1px solid var(--rule);
  font-family: var(--font-mono);
  background: var(--sheet);
}

.detail__ending {
  margin-left: var(--space-2);
  font-family: var(--font-sans);
  font-size: var(--size-small);
  font-weight: 600;
  color: var(--turquoise-ink);
  user-select: none;
}

.detail__ending--bare {
  padding: 0 0.3em;
  border: 1px solid var(--proof);
  color: var(--proof);
}

.detail__note {
  max-width: 65ch;
  color: var(--ink-2);
}

@media (max-width: 64rem) {
  .detail__head,
  .detail__panel {
    padding-left: var(--space-4);
    padding-right: var(--space-4);
  }

  .detail__tabs {
    gap: var(--space-4);
    padding: 0 var(--space-4);
    overflow-x: auto;
  }
}
</style>
