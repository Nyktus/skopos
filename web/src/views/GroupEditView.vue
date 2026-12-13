<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref } from 'vue';
import { onBeforeRouteLeave, onBeforeRouteUpdate, RouterLink, useRouter } from 'vue-router';
import { ApiError, captureStaleNote, createGroup, getGroup, isAborted, updateGroup, type GroupSettings } from '../api/client';
import AppIcon from '../components/AppIcon.vue';
import ConfirmDialog from '../components/ConfirmDialog.vue';
import HexView from '../components/HexView.vue';
import NoticeList from '../components/NoticeList.vue';
import { size, utf8 } from '../lib/bytes';
import { groupName } from '../lib/groups';
import { carry, useNotices } from '../lib/notices';
import { useAborts } from '../lib/live';
import {
  bodyHint,
  bodyText,
  hasNoBody,
  headerNameHint,
  headerValueHint,
  hidden,
  hostHint,
  limitHint,
  limits,
  prefixHint,
  punycode,
  statusHint,
} from '../lib/settings';

// The settings of one group, or of a new one. The hints follow the rules of
// the server while typing, but never block saving: the server checks again,
// and its answer is shown when it refuses.
const props = defineProps<{ id?: string }>();

const router = useRouter();
const signal = useAborts();
const { notices, error, note, dismiss, clear } = useNotices();
const confirm = ref<InstanceType<typeof ConfirmDialog> | null>(null);
// Name fields by row, for moving the focus when rows come and go; the order
// of a ref array in v-for is not guaranteed.
const headerNames = new Map<number, HTMLInputElement>();

function setHeaderName(el: unknown, key: number) {
  if (el instanceof HTMLInputElement) headerNames.set(key, el);
  else headerNames.delete(key);
}
const addButton = ref<HTMLButtonElement | null>(null);
const heading = ref<HTMLElement | null>(null);

const isNew = computed(() => props.id === undefined);
const groupId = computed(() => (props.id === undefined ? null : Number(props.id)));
const phase = ref<'loading' | 'ready' | 'missing' | 'failed'>(isNew.value ? 'ready' : 'loading');
const loadError = ref('');
const saving = ref(false);
const loadedName = ref('');

interface HeaderRow {
  key: number;
  name: string;
  value: string;
}

// The body is text while it can be edited as text without a change to its
// bytes; otherwise it keeps the stored bytes until the analyst replaces them.
type Body = { mode: 'text'; text: string } | { mode: 'bytes'; bytes: Uint8Array; reason: string };

const form = reactive({
  pathPrefix: '/',
  host: '',
  limit: 25 as number | string,
  status: 200 as number | string,
  responder: 'static',
  headers: [] as HeaderRow[],
  body: { mode: 'text', text: '' } as Body,
});
let nextKey = 1;
const saved = ref('');

function settings(): GroupSettings {
  return {
    pathPrefix: form.pathPrefix,
    host: form.host,
    limit: Number(form.limit),
    response: {
      responder: form.responder,
      status: Number(form.status),
      // A row left completely empty is not a header.
      headers: form.headers.filter((h) => h.name !== '' || h.value !== '').map((h) => ({ name: h.name, value: h.value })),
      body: form.body.mode === 'text' ? utf8(form.body.text) : form.body.bytes,
    },
  };
}

// What the form holds, to tell whether it changed since it was loaded or
// saved. Bytes of a kept body compare by identity: they do not change.
function snapshot(): string {
  const s = settings();
  return JSON.stringify({ ...s, response: { ...s.response, body: form.body.mode === 'text' ? form.body.text : 'kept' } });
}

const dirty = computed(() => phase.value === 'ready' && snapshot() !== saved.value);

onMounted(async () => {
  // The page replaces the list; the focus starts at its title.
  heading.value?.focus();
  if (isNew.value) {
    saved.value = snapshot();
    return;
  }
  const id = groupId.value;
  if (id === null || !Number.isSafeInteger(id)) {
    phase.value = 'missing';
    return;
  }
  try {
    const g = await getGroup(id, signal);
    form.pathPrefix = g.pathPrefix;
    form.host = g.host;
    form.limit = g.limit;
    form.status = g.response.status;
    form.responder = g.response.responder;
    form.headers = g.response.headers.map((h) => ({ key: nextKey++, name: h.name, value: h.value }));
    const t = bodyText(g.response.body);
    form.body = 'text' in t ? { mode: 'text', text: t.text } : { mode: 'bytes', bytes: g.response.body, reason: t.reason };
    loadedName.value = groupName(g);
    phase.value = 'ready';
    saved.value = snapshot();
  } catch (err) {
    if (isAborted(err)) return;
    if (err instanceof ApiError && err.status === 404) {
      phase.value = 'missing';
    } else {
      phase.value = 'failed';
      loadError.value = err instanceof ApiError ? err.message : 'The group could not be loaded.';
    }
  }
});

const title = computed(() => (isNew.value ? 'New group' : loadedName.value ? `Group ${loadedName.value}` : 'Group'));

const hints = computed(() => {
  const status = Number(form.status);
  const bytes = form.body.mode === 'text' ? utf8(form.body.text).length : form.body.bytes.length;
  return {
    prefix: prefixHint(form.pathPrefix),
    host: hostHint(form.host),
    suggestion: punycode(form.host),
    limit: limitHint(Number(form.limit)),
    status: statusHint(status),
    body: bodyHint(bytes, status),
    bytes,
    noBody: hasNoBody(status),
    hiddenInBody: form.body.mode === 'text' ? hidden(form.body.text) : [],
    headers: form.headers.map((h) => (h.name === '' && h.value === '' ? { name: '', value: '', hidden: [] } : { name: headerNameHint(h.name), value: headerValueHint(h.value), hidden: hidden(h.value) })),
  };
});

function addHeader() {
  if (form.headers.length >= limits.headers) return;
  const key = nextKey++;
  form.headers.push({ key, name: '', value: '' });
  void nextTick(() => headerNames.get(key)?.focus());
}

function removeHeader(index: number) {
  form.headers.splice(index, 1);
  const row = form.headers[Math.min(index, form.headers.length - 1)];
  void nextTick(() => {
    const next = row && headerNames.get(row.key);
    if (next) next.focus();
    else addButton.value?.focus();
  });
}

function replaceBody() {
  form.body = { mode: 'text', text: '' };
}

function useSuggestion() {
  if (hints.value.suggestion) form.host = hints.value.suggestion;
}

async function save() {
  if (saving.value || phase.value !== 'ready') return;
  saving.value = true;
  clear();
  const s = settings();
  try {
    const id = groupId.value;
    const r = id === null ? await createGroup(s, signal) : await updateGroup(id, s, signal);
    saved.value = snapshot();
    carry('done', `${isNew.value ? 'Created' : 'Saved'} ${groupName(r.value)}.`);
    if (!r.captureUpdated) carry('note', captureStaleNote);
    await router.push({ name: 'groups' });
  } catch (err) {
    if (isAborted(err)) return;
    if (err instanceof ApiError && err.status === 400) {
      error(new ApiError('http', `The server refused the settings: ${err.detail ? `${err.detail}.` : err.message}`));
    } else if (err instanceof ApiError && err.status === 404) {
      note('The group no longer exists. It may have been deleted meanwhile; nothing was saved.');
    } else {
      error(err, 'The group could not be saved.');
    }
  } finally {
    saving.value = false;
  }
}

// Leaving with changes asks first: in the page by the dialog, and when the
// tab closes or reloads by the browser's own question.
async function mayLeave() {
  if (!dirty.value) return true;
  return (await confirm.value?.ask()) ?? true;
}

// Going to another group, or from a group to a new one, keeps the route
// record and is an update rather than a leave; it asks the same.
onBeforeRouteLeave(mayLeave);
onBeforeRouteUpdate(mayLeave);

function onBeforeUnload(event: BeforeUnloadEvent) {
  if (dirty.value) event.preventDefault();
}

onMounted(() => window.addEventListener('beforeunload', onBeforeUnload));
onBeforeUnmount(() => window.removeEventListener('beforeunload', onBeforeUnload));
</script>

<template>
  <section
    class="sheet"
    aria-labelledby="group-title"
  >
    <RouterLink
      class="edit__back label"
      :to="{ name: 'groups' }"
    >
      <AppIcon name="back" />All groups
    </RouterLink>
    <div class="sheet__head">
      <h1
        id="group-title"
        ref="heading"
        class="sheet__title"
        tabindex="-1"
      >
        {{ title }}
      </h1>
      <p class="sheet__lede">
        A group records requests whose path starts with its prefix, on its host or on any host, up to its limit per capture window,
        and answers each with its response. Requests it does not record get the same 404 as any other.
      </p>
    </div>

    <NoticeList
      :notices="notices"
      @dismiss="dismiss"
    />

    <p
      v-if="phase === 'loading'"
      class="edit__state"
    >
      Loading the group…
    </p>
    <div
      v-else-if="phase === 'missing'"
      class="edit__state"
    >
      <p>There is no group with this ID. It may have been deleted.</p>
      <RouterLink :to="{ name: 'groups' }">
        Back to the groups
      </RouterLink>
    </div>
    <div
      v-else-if="phase === 'failed'"
      class="edit__state edit__state--error"
      role="alert"
    >
      <p>{{ loadError }}</p>
      <RouterLink :to="{ name: 'groups' }">
        Back to the groups
      </RouterLink>
    </div>

    <form
      v-else
      class="form"
      novalidate
      @submit.prevent="save"
    >
      <!-- Labels hold the name only; the hint is the description, so that a
           screen reader does not read it twice. -->
      <div class="field">
        <label
          class="field__label"
          for="prefix"
        >Path prefix</label>
        <input
          id="prefix"
          v-model="form.pathPrefix"
          class="input mono"
          autocomplete="off"
          spellcheck="false"
          :aria-invalid="hints.prefix ? 'true' : 'false'"
          aria-describedby="prefix-hint"
        >
        <span
          id="prefix-hint"
          class="field__hint"
          :class="{ 'field__hint--error': hints.prefix }"
        >{{ hints.prefix || 'Starts with /. Matches at segment boundaries: /test takes /test and /test/a, not /testx.' }}</span>
      </div>

      <div class="field">
        <label
          class="field__label"
          for="host"
        >Host</label>
        <input
          id="host"
          v-model="form.host"
          class="input mono"
          autocomplete="off"
          spellcheck="false"
          :aria-invalid="hints.host ? 'true' : 'false'"
          aria-describedby="host-hint"
        >
        <span
          id="host-hint"
          class="field__hint"
          :class="{ 'field__hint--error': hints.host }"
        >{{ hints.host || 'Empty matches every host. Stored in lower case, without port 80 or 443: it matches on the HTTP and the HTTPS listener.' }}</span>
        <span
          v-if="hints.suggestion"
          class="field__hint field__hint--note edit__suggestion"
        >
          <span>Punycode, as the browser writes it: <span class="mono">{{ hints.suggestion }}</span></span>
          <button
            type="button"
            class="button"
            @click="useSuggestion"
          >Use it</button>
        </span>
      </div>

      <div class="field field--narrow">
        <label
          class="field__label"
          for="limit"
        >Limit</label>
        <input
          id="limit"
          v-model="form.limit"
          class="input mono"
          type="number"
          :min="limits.minLimit"
          :max="limits.maxLimit"
          step="1"
          :aria-invalid="hints.limit ? 'true' : 'false'"
          aria-describedby="limit-hint"
        >
        <span
          id="limit-hint"
          class="field__hint"
          :class="{ 'field__hint--error': hints.limit }"
        >{{ hints.limit || 'Requests per capture window. A change applies from the next start.' }}</span>
      </div>

      <div class="field field--narrow">
        <label
          class="field__label"
          for="status"
        >Response status</label>
        <input
          id="status"
          v-model="form.status"
          class="input mono"
          type="number"
          min="200"
          max="599"
          step="1"
          :aria-invalid="hints.status ? 'true' : 'false'"
          aria-describedby="status-hint"
        >
        <span
          id="status-hint"
          class="field__hint"
          :class="{ 'field__hint--error': hints.status }"
        >{{ hints.status || (hints.noBody ? 'No body with this status.' : '200 to 599.') }}</span>
      </div>

      <fieldset class="field field--full edit__headers">
        <legend class="field__label">
          Response headers <span class="edit__count">{{ form.headers.length }} of {{ limits.headers }}</span>
        </legend>
        <p class="field__hint">
          Sent exactly as written, together with Content-Length, Date and Connection: close. Without a Content-Type, none is sent.
        </p>
        <ol
          v-if="form.headers.length > 0"
          class="edit__rows"
        >
          <li
            v-for="(h, i) in form.headers"
            :key="h.key"
            class="edit__row"
          >
            <input
              :ref="(el) => setHeaderName(el, h.key)"
              v-model="h.name"
              class="input mono"
              autocomplete="off"
              spellcheck="false"
              placeholder="Name"
              :aria-label="`Name of header ${i + 1}`"
              :aria-invalid="hints.headers[i]?.name ? 'true' : 'false'"
              :aria-describedby="`header-hint-${h.key}`"
            >
            <input
              v-model="h.value"
              class="input mono"
              autocomplete="off"
              spellcheck="false"
              placeholder="Value"
              :aria-label="`Value of header ${i + 1}`"
              :aria-invalid="hints.headers[i]?.value ? 'true' : 'false'"
              :aria-describedby="`header-hint-${h.key}`"
            >
            <button
              type="button"
              class="button edit__remove"
              :aria-label="`Remove header ${i + 1}`"
              @click="removeHeader(i)"
            >
              <AppIcon name="trash" />
            </button>
            <span
              :id="`header-hint-${h.key}`"
              class="field__hint edit__row-hint"
              :class="{
                'field__hint--error': hints.headers[i]?.name || hints.headers[i]?.value,
                'field__hint--note': !hints.headers[i]?.name && !hints.headers[i]?.value && hints.headers[i]?.hidden.length,
              }"
            >{{
              hints.headers[i]?.name ||
                hints.headers[i]?.value ||
                (hints.headers[i]?.hidden.length ? `The value holds characters you cannot see: ${hints.headers[i]?.hidden.join(', ')}.` : '')
            }}</span>
          </li>
        </ol>
        <div>
          <button
            ref="addButton"
            type="button"
            class="button"
            :disabled="form.headers.length >= limits.headers"
            @click="addHeader"
          >
            <AppIcon name="plus" />Add header
          </button>
        </div>
      </fieldset>

      <div
        v-if="form.body.mode === 'text'"
        class="field field--full"
      >
        <label
          class="field__label"
          for="body"
        >Response body</label>
        <textarea
          id="body"
          v-model="form.body.text"
          class="input"
          spellcheck="false"
          :aria-invalid="hints.body ? 'true' : 'false'"
          aria-describedby="body-hint body-hidden"
        />
        <span
          id="body-hint"
          class="field__hint"
          :class="{ 'field__hint--error': hints.body }"
        >{{ hints.body || `${size(hints.bytes)} of 64 KiB, sent as UTF-8.` }}</span>
        <span
          v-if="hints.hiddenInBody.length > 0"
          id="body-hidden"
          class="field__hint field__hint--note"
        >The body holds characters you cannot see: {{ hints.hiddenInBody.join(', ') }}.</span>
      </div>
      <div
        v-else
        class="field field--full"
      >
        <span class="field__label">Response body</span>
        <p class="field__hint field__hint--note">
          {{ form.body.reason }} It is kept byte for byte as stored ({{ size(form.body.bytes.length) }}), and cannot be edited as text
          without changing it.
        </p>
        <HexView
          :bytes="form.body.bytes"
          label="Stored body"
        />
        <div>
          <button
            type="button"
            class="button"
            @click="replaceBody"
          >
            <AppIcon name="edit" />Replace with text
          </button>
        </div>
      </div>

      <div class="form__actions">
        <button
          type="submit"
          class="button button--primary"
          :aria-disabled="saving ? 'true' : undefined"
          :class="{ 'button--waiting': saving }"
        >
          {{ saving ? 'Saving…' : isNew ? 'Create group' : 'Save group' }}
        </button>
        <RouterLink
          class="button edit__cancel"
          :to="{ name: 'groups' }"
        >
          Cancel
        </RouterLink>
      </div>
    </form>

    <ConfirmDialog
      ref="confirm"
      title="Leave without saving?"
      confirm="Leave"
      cancel="Keep editing"
    >
      <p>The changes to this group are lost.</p>
    </ConfirmDialog>
  </section>
</template>

<style scoped>
.edit__back {
  display: inline-flex;
  align-items: center;
  justify-self: start;
  gap: var(--space-2);
  margin-bottom: calc(-1 * var(--space-2));
  color: var(--turquoise-ink);
  text-decoration: none;
}

.edit__back:hover {
  text-decoration: underline;
}

.sheet__title:focus {
  outline: none;
}

.sheet__title:focus-visible {
  outline: 2px solid var(--ink);
}

.edit__state {
  display: grid;
  gap: var(--space-2);
  max-width: 70ch;
  padding: var(--space-5) var(--space-4);
  border: 1px solid var(--rule);
  background: var(--sheet);
}

.edit__state--error {
  border-left: 4px solid var(--proof);
  background: var(--proof-wash);
}

.edit__headers {
  display: grid;
  gap: var(--space-3);
  min-width: 0;
  margin: 0;
  padding: 0;
  border: 0;
}

.edit__headers legend {
  padding: 0;
  margin-bottom: var(--space-1);
}

.edit__count {
  margin-left: var(--space-2);
  color: var(--ink-3);
}

.edit__rows {
  display: grid;
  gap: var(--space-2);
}

.edit__row {
  display: grid;
  grid-template-columns: minmax(8rem, 2fr) minmax(0, 3fr) auto;
  gap: var(--space-2);
  align-items: start;
}

.edit__row-hint {
  grid-column: 1 / -1;
}

.edit__row-hint:empty {
  display: none;
}

.edit__remove {
  min-height: 2.5rem;
  padding: 0 var(--space-3);
}

.edit__suggestion {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2) var(--space-3);
}

.edit__cancel {
  text-decoration: none;
}

@media (max-width: 48rem) {
  .edit__row {
    grid-template-columns: minmax(0, 1fr) auto;
  }

  .edit__row > input:nth-child(2) {
    grid-column: 1;
  }
}
</style>
