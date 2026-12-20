<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue';
import { RouterLink, useRoute } from 'vue-router';
import { ApiError, getBody, getMatches, getRequest, isAborted, listRequests, type BodyMode, type BodyPart, type CapturedRequest, type Matches } from '../api/client';
import { useAborts, useLive } from '../lib/live';
import { detailOf, previewBytes } from '../lib/requests';
import RequestDetailView from './RequestDetailView.vue';

// The detail of one captured request, loaded from the API: the request with
// its structure, and the first part of its body. A request does not change
// once it is stored, so the pane loads it once per ID; the body view loads
// the decoded data of a chunked body or the decompressed body when the
// analyst asks for it.
const props = defineProps<{
  id: string;
  groupName: (id: number) => string;
  deleteBusy?: boolean;
}>();

// The page owns the question and the call; it gets the time of the request
// for the question, because the list may not hold the request.
const emit = defineEmits<{ delete: [id: string, received: string] }>();

const captured = shallowRef<CapturedRequest | null>(null);
const received = shallowRef<BodyPart>({ bytes: new Uint8Array(), total: 0 });
// The derived forms of the body that were loaded.
const derived = shallowRef<Partial<Record<BodyMode, BodyPart>>>({});
const mode = ref<BodyMode>('received');
const loading = ref(true);
const error = ref('');
const bodyLoading = ref(false);
const bodyError = ref('');
const viewSignal = useAborts();
const route = useRoute();
// A request that is gone stays gone; trying again only makes sense for
// other errors.
const gone = ref(false);
let current: AbortController | null = null;
let bodyCtrl: AbortController | null = null;

const goneText = 'This request no longer exists. It was deleted, or its group was.';

function errorText(err: unknown): string {
  if (err instanceof ApiError && err.status === 404) return goneText;
  return err instanceof ApiError ? err.message : 'The request could not be loaded.';
}

async function load() {
  current?.abort();
  bodyCtrl?.abort();
  const ctrl = new AbortController();
  current = ctrl;
  const signal = AbortSignal.any([ctrl.signal, viewSignal]);
  loading.value = true;
  error.value = '';
  gone.value = false;
  bodyError.value = '';
  bodyLoading.value = false;
  mode.value = 'received';
  derived.value = {};
  try {
    const c = await getRequest(Number(props.id), signal);
    let body: BodyPart = { bytes: new Uint8Array(), total: 0 };
    if (c.request.bodyStored > 0) {
      try {
        body = await getBody(c.request.id, 'received', previewBytes, signal);
      } catch (err) {
        if (isAborted(err)) throw err;
        bodyError.value = `The body could not be loaded. ${errorText(err)}`;
      }
    }
    if (current !== ctrl) return;
    captured.value = c;
    received.value = body;
  } catch (err) {
    if (isAborted(err) || current !== ctrl) return;
    captured.value = null;
    error.value = errorText(err);
    gone.value = err instanceof ApiError && err.status === 404;
  } finally {
    if (current === ctrl) loading.value = false;
  }
}

// The size of a derived form of the body, which the detail tells.
function derivedSize(c: CapturedRequest, want: BodyMode): number {
  return (want === 'decoded' ? c.body.decodedSize : c.body.decompressed?.size) ?? 0;
}

async function setMode(want: BodyMode) {
  const c = captured.value;
  if (!c || want === mode.value) return;
  mode.value = want;
  bodyError.value = '';
  // The form asked for before is not wanted any more.
  bodyCtrl?.abort();
  bodyCtrl = null;
  bodyLoading.value = false;
  if (want === 'received' || derived.value[want]) return;
  // An empty body needs no request.
  if (derivedSize(c, want) === 0) {
    derived.value = { ...derived.value, [want]: { bytes: new Uint8Array(), total: 0 } };
    return;
  }
  const ctrl = new AbortController();
  bodyCtrl = ctrl;
  bodyLoading.value = true;
  try {
    const part = await getBody(c.request.id, want, previewBytes, AbortSignal.any([ctrl.signal, viewSignal]));
    if (bodyCtrl === ctrl) derived.value = { ...derived.value, [want]: part };
  } catch (err) {
    if (isAborted(err) || bodyCtrl !== ctrl) return;
    bodyError.value = `The ${want} body could not be loaded. ${errorText(err)}`;
  } finally {
    if (bodyCtrl === ctrl) bodyLoading.value = false;
  }
}

watch(() => props.id, load, { immediate: true });

// A stored request never changes, but it can be deleted in another tab or
// with its group. When groups changed, one cheap question says whether it
// still exists: a list bounded on both sides (both bounds are exclusive)
// holds at most that request. The detail is not loaded again, and the pane
// stays as it is when the request exists or the question fails.
useLive(
  async (s) => {
    if (loading.value || gone.value || !captured.value) return;
    const asked = props.id;
    const id = Number(asked);
    const page = await listRequests({ after: id > 1 ? id - 1 : null, before: id + 1, limit: 1 }, s);
    if (asked !== props.id || page.requests.length > 0) return;
    current?.abort();
    bodyCtrl?.abort();
    captured.value = null;
    gone.value = true;
    error.value = goneText;
  },
  { kinds: ['groups'] },
);

// The search term of the list, from the address. The server says where it
// occurs; the page never searches captured bytes itself. A failure only
// leaves the matches unframed, the request is still shown.
const term = computed(() => (typeof route.query.q === 'string' ? route.query.q : ''));
const found = shallowRef<{ term: string; matches: Matches } | null>(null);
let matchCtrl: AbortController | null = null;
watch(
  [() => props.id, term],
  async ([id, q]) => {
    matchCtrl?.abort();
    found.value = null;
    if (!q) return;
    const ctrl = new AbortController();
    matchCtrl = ctrl;
    try {
      const matches = await getMatches(Number(id), q, AbortSignal.any([ctrl.signal, viewSignal]));
      if (matchCtrl === ctrl) found.value = { term: q, matches };
    } catch {
      // The list shows the error of a term the server refuses.
    }
  },
  { immediate: true },
);

const detail = computed(() => {
  const c = captured.value;
  if (!c) return null;
  const m = mode.value;
  const shown = m === 'received' ? received.value : (derived.value[m] ?? { bytes: new Uint8Array(), total: derivedSize(c, m) });
  return detailOf(c, props.groupName(c.request.groupId), received.value, { part: shown, mode: m }, found.value);
});
</script>

<template>
  <section
    v-if="error"
    class="pane__state"
    aria-live="polite"
  >
    <h1 class="pane__title">
      Request {{ id }}
    </h1>
    <p
      class="pane__error"
      role="alert"
    >
      {{ error }}
    </p>
    <RouterLink
      v-if="gone"
      class="button pane__back"
      :to="{ name: 'requests', query: route.query }"
    >
      Back to the list
    </RouterLink>
    <button
      v-else
      type="button"
      class="button"
      @click="load"
    >
      Try again
    </button>
  </section>
  <RequestDetailView
    v-else-if="detail"
    :class="{ 'pane--loading': loading }"
    :aria-busy="loading ? 'true' : 'false'"
    :request="detail"
    :body-loading="bodyLoading"
    :body-error="bodyError"
    :delete-busy="deleteBusy"
    @body-mode="setMode"
    @delete="emit('delete', props.id, detail.received)"
  />
  <section
    v-else
    class="pane__state"
    aria-busy="true"
  >
    <p class="pane__wait">
      Loading request {{ id }}…
    </p>
  </section>
</template>

<style scoped>
.pane__state {
  display: grid;
  align-content: start;
  justify-items: start;
  gap: var(--space-3);
  padding: var(--space-5) var(--space-6);
}

.pane__title {
  font-size: var(--size-display);
  font-weight: 800;
  letter-spacing: -0.02em;
}

.pane__error {
  max-width: 65ch;
  font-weight: 600;
  color: var(--proof);
}

.pane__back {
  color: var(--ink);
  text-decoration: none;
}

.pane__wait {
  color: var(--ink-2);
}

/* The request before stays while the next one loads, dimmed, so that
   stepping with J and K does not flash an empty pane. */
.pane--loading {
  opacity: 0.55;
  transition: opacity 120ms var(--ease-out);
}
</style>
