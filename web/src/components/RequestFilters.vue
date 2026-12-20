<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { isJA4, type RequestFilter } from '../api/client';
import { isAddress, timeInput, timeOfInput } from '../lib/filters';
import type { CodeChoice } from '../lib/requests';

// The search and the filters of the list. The form only collects what the
// analyst typed; applying it puts it into the address, and the server checks
// every value and runs the search. A term the server refuses comes back as
// the error of the list. The search field stays in sight; the other filters
// fold away, and open by themselves when one of them is set.
const props = defineProps<{
  filter: RequestFilter;
  findings: CodeChoice[];
  anomalies: CodeChoice[];
}>();

const emit = defineEmits<{ apply: [filter: RequestFilter] }>();

const q = ref('');
const method = ref('');
const since = ref('');
const until = ref('');
const bodyMin = ref('');
const bodyMax = ref('');
const finding = ref('');
const anomaly = ref('');
const ja4 = ref('');
const client = ref('');
const open = ref(false);

// The form follows the address, also when the back button changes it.
watch(
  () => props.filter,
  (f) => {
    q.value = f.q ?? '';
    method.value = f.method ?? '';
    since.value = timeInput(f.since ?? '');
    until.value = timeInput(f.until ?? '');
    bodyMin.value = f.bodyMin != null ? String(f.bodyMin) : '';
    bodyMax.value = f.bodyMax != null ? String(f.bodyMax) : '';
    finding.value = f.finding ?? '';
    anomaly.value = f.anomaly ?? '';
    ja4.value = f.ja4 ?? '';
    client.value = f.client ?? '';
    if (f.method || f.since || f.until || f.bodyMin != null || f.bodyMax != null || f.finding || f.anomaly || f.ja4 || f.client) open.value = true;
  },
  { immediate: true },
);

// A size field takes whole bytes; anything else is a hint, not a filter.
function sizeOf(v: string): number | null | 'bad' {
  const t = v.trim();
  if (t === '') return null;
  if (!/^(0|[1-9]\d{0,15})$/.test(t) || !Number.isSafeInteger(Number(t))) return 'bad';
  return Number(t);
}
const minSize = computed(() => sizeOf(bodyMin.value));
// A fingerprint has a fixed form; a pasted one may come with spaces around.
const badJA4 = computed(() => ja4.value.trim() !== '' && !isJA4(ja4.value.trim()));
const maxSize = computed(() => sizeOf(bodyMax.value));
// An address is checked by the server, which finds every spelling of it.
const badClient = computed(() => client.value.trim() !== '' && !isAddress(client.value.trim()));
// The index holds sequences of three characters; a shorter term would find
// nothing, so the form says so before the server does.
const shortTerm = computed(() => q.value !== '' && [...q.value].length < 3);
// The server counts the bytes of the term; a character can take up to four.
const longTerm = computed(() => new TextEncoder().encode(q.value).length > 256);
const termHint = computed(() => {
  if (shortTerm.value) return 'Type at least 3 characters.';
  if (longTerm.value) return 'The term is longer than 256 bytes.';
  return 'Text in the head or the first 64 KiB of the body, also decoded from chunks or decompressed. A to Z match in either case.';
});

// A time the field shows unchanged keeps its value from the address, with
// the fraction of a second that the field cannot show.
function timeOf(field: string, kept: string | undefined): string {
  return kept && field === timeInput(kept) ? kept : timeOfInput(field);
}

function apply() {
  if (minSize.value === 'bad' || maxSize.value === 'bad' || badJA4.value || badClient.value || shortTerm.value || longTerm.value) return;
  emit('apply', {
    q: q.value,
    method: method.value,
    since: timeOf(since.value, props.filter.since),
    until: timeOf(until.value, props.filter.until),
    bodyMin: minSize.value,
    bodyMax: maxSize.value,
    finding: finding.value,
    anomaly: anomaly.value,
    ja4: ja4.value.trim(),
    client: client.value.trim(),
  });
}

function clear() {
  emit('apply', {});
}
</script>

<template>
  <form
    class="filters"
    role="search"
    aria-label="Search and filter the requests"
    @submit.prevent="apply"
  >
    <div class="filters__line">
      <label class="field filters__search">
        <span class="field__label">Search</span>
        <input
          v-model="q"
          class="input mono"
          type="search"
          name="q"
          autocomplete="off"
          spellcheck="false"
          :aria-invalid="shortTerm || longTerm ? 'true' : undefined"
          aria-describedby="filters-search-hint"
        >
      </label>
      <button
        type="submit"
        class="button button--primary"
      >
        Apply
      </button>
      <button
        type="button"
        class="button"
        @click="clear"
      >
        Clear
      </button>
      <button
        type="button"
        class="filters__toggle"
        :aria-expanded="open ? 'true' : 'false'"
        aria-controls="filters-more"
        @click="open = !open"
      >
        {{ open ? 'Fewer filters' : 'More filters' }}
      </button>
    </div>
    <p
      id="filters-search-hint"
      class="field__hint"
      :class="{ 'field__hint--error': shortTerm || longTerm }"
    >
      {{ termHint }}
    </p>
    <div
      v-show="open"
      id="filters-more"
      class="filters__more"
    >
      <label class="field">
        <span class="field__label">Method</span>
        <input
          v-model="method"
          class="input mono"
          name="method"
          maxlength="1024"
          autocomplete="off"
          spellcheck="false"
          list="filters-methods"
        >
        <datalist id="filters-methods">
          <option value="GET" />
          <option value="POST" />
          <option value="PUT" />
          <option value="DELETE" />
          <option value="HEAD" />
          <option value="OPTIONS" />
          <option value="PATCH" />
        </datalist>
      </label>
      <label class="field">
        <span class="field__label">From, UTC</span>
        <input
          v-model="since"
          class="input"
          :class="{ 'input--empty': !since }"
          type="datetime-local"
          step="1"
          name="since"
        >
      </label>
      <label class="field">
        <span class="field__label">Before, UTC</span>
        <input
          v-model="until"
          class="input"
          :class="{ 'input--empty': !until }"
          type="datetime-local"
          step="1"
          name="until"
        >
      </label>
      <label class="field">
        <span class="field__label">Body at least, bytes</span>
        <input
          v-model="bodyMin"
          class="input"
          inputmode="numeric"
          name="body_min"
          autocomplete="off"
          :aria-invalid="minSize === 'bad' ? 'true' : undefined"
        >
      </label>
      <label class="field">
        <span class="field__label">Body at most, bytes</span>
        <input
          v-model="bodyMax"
          class="input"
          inputmode="numeric"
          name="body_max"
          autocomplete="off"
          :aria-invalid="maxSize === 'bad' ? 'true' : undefined"
        >
      </label>
      <label class="field">
        <span class="field__label">Finding</span>
        <select
          v-model="finding"
          class="input"
          name="finding"
        >
          <option value="">Any</option>
          <option
            v-for="c in findings"
            :key="c.code"
            :value="c.code"
          >{{ c.title }}</option>
        </select>
      </label>
      <label class="field">
        <span class="field__label">Anomaly</span>
        <select
          v-model="anomaly"
          class="input"
          name="anomaly"
        >
          <option value="">Any</option>
          <option
            v-for="c in anomalies"
            :key="c.code"
            :value="c.code"
          >{{ c.title }}</option>
        </select>
      </label>
      <label class="field filters__ja4">
        <span class="field__label">JA4</span>
        <input
          v-model="ja4"
          class="input mono"
          name="ja4"
          maxlength="64"
          autocomplete="off"
          spellcheck="false"
          placeholder="t13d1516h2_8daaf6152771_e5627efa2ab1"
          :aria-invalid="badJA4 ? 'true' : undefined"
        >
      </label>
      <label class="field">
        <span class="field__label">Client address</span>
        <input
          v-model="client"
          class="input mono"
          name="client"
          maxlength="45"
          autocomplete="off"
          spellcheck="false"
          placeholder="192.0.2.1"
          :aria-invalid="badClient ? 'true' : undefined"
        >
      </label>
      <p
        v-if="badJA4"
        class="field__hint field__hint--error filters__wide"
        role="alert"
      >
        A JA4 fingerprint has three parts, such as t13d1516h2_8daaf6152771_e5627efa2ab1.
      </p>
      <p
        v-if="badClient"
        class="field__hint field__hint--error filters__wide"
        role="alert"
      >
        A client address is an IP address, such as 192.0.2.1 or 2001:db8::1.
      </p>
      <p
        v-if="minSize === 'bad' || maxSize === 'bad'"
        class="field__hint field__hint--error filters__wide"
        role="alert"
      >
        Body sizes are whole bytes, such as 1024.
      </p>
    </div>
  </form>
</template>

<style scoped>
/* Safari fills an empty date field with a date and time in grey, which reads
   like a value that filters the list. Empty and not being edited, the
   field shows nothing. */
.input--empty:not(:focus)::-webkit-datetime-edit {
  opacity: 0;
}

.filters {
  display: grid;
  gap: var(--space-1);
  padding: var(--space-2) var(--space-5) var(--space-3);
  border-bottom: 1px solid var(--rule);
}

.filters__line {
  display: flex;
  align-items: end;
  gap: var(--space-2);
}

.filters__search {
  flex: 1;
  max-width: 40rem;
}

.filters__toggle {
  min-height: 2.25rem;
  padding: 0 var(--space-2);
  border: 0;
  font-size: var(--size-small);
  font-weight: 700;
  color: var(--turquoise-ink);
  background: none;
  text-decoration: underline;
  text-underline-offset: 0.2em;
}

.filters__more {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(11rem, 1fr));
  gap: var(--space-2) var(--space-3);
  padding-top: var(--space-2);
}

.filters__wide {
  grid-column: 1 / -1;
}

/* A fingerprint has 36 characters and reads best on one line. */
.filters__ja4 {
  grid-column: span 2;
}
</style>
