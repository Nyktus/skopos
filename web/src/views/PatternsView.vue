<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import ByteText from '../components/ByteText';
import AppIcon from '../components/AppIcon.vue';
import GroupBand from '../components/GroupBand.vue';
import GroupBoard from '../components/GroupBoard.vue';
import HexView from '../components/HexView.vue';
import NotRecorded from '../components/NotRecorded.vue';
import ProofGalley from '../components/ProofGalley.vue';
import ProofMark from '../components/ProofMark.vue';
import RequestDetailView from '../components/RequestDetailView.vue';
import RequestSlips from '../components/RequestSlips.vue';
import { size, utf8 } from '../lib/bytes';
import type { GroupView, MarkKind, RequestSlip } from '../model';
import * as sample from '../patterns/sample';
import { captureStatus } from '../stores/status';

// The pattern page: every component of the shell with synthetic data, in the
// arrangement the real views will use. It exists in development builds only
// and talks to no API.

// ?section=requests|groups|link|marks|states|form shows one section alone, for
// checking it on its own and for screenshots.
const only = new URLSearchParams(location.search).get('section');
const show = (name: string) => only === null || only === name;

const groups = ref<GroupView[]>(sample.groups.map((g) => ({ ...g })));
const slips = ref<RequestSlip[]>([...sample.slips]);
const waiting = ref<RequestSlip[]>([...sample.arrivals]);
const fresh = ref<string[]>([]);
const selected = ref<string | null>('1042');
const filter = ref<number | null>(null);

const shown = computed(() => {
  const g = groups.value.find((x) => x.id === filter.value);
  return g ? slips.value.filter((s) => s.group.startsWith(g.pathPrefix) && (g.pathPrefix !== '/' || s.group.includes('catch-all'))) : slips.value;
});
const current = computed(() => {
  const s = slips.value.find((x) => x.id === selected.value);
  return s ? sample.detailFor(s) : sample.detail;
});
const linkLine = 4;
const linkRange = computed((): [number, number] => {
  const l = sample.detail.lines[linkLine];
  return l ? [l.start, l.end] : [0, 0];
});
const globalTotal = sample.globalNotRecorded.reduce((n, r) => n + r.count, 0);

function showWaiting() {
  fresh.value = waiting.value.map((s) => s.id);
  slips.value = [...waiting.value, ...slips.value];
  waiting.value = [];
}

function reorder(ids: number[]) {
  groups.value = ids.map((id) => groups.value.find((g) => g.id === id) as GroupView);
}

function setState(id: number, state: GroupView['state']) {
  groups.value = groups.value.map((g) => (g.id === id ? { ...g, state, captured: state === 'running' && g.state !== 'running' ? 0 : g.captured } : g));
}

const marks: { kind: MarkKind; text: string }[] = [
  { kind: 'differs', text: 'A declared value differs from what arrived.' },
  { kind: 'conflict', text: 'Two parts of the request contradict each other.' },
  { kind: 'duplicate', text: 'A field that should appear once came twice.' },
  { kind: 'invisible', text: 'The value holds characters a reader cannot see.' },
  { kind: 'untrusted', text: 'Forwarding data from a peer that is no trusted proxy.' },
  { kind: 'cut', text: 'The value is longer than the view shows.' },
];

// The settings of a group, as the form in 02c will ask for them.
const body = ref('{"ok":true}');
const bodyBytes = computed(() => utf8(body.value).length);
const prefix = ref('/hooks/github');
const prefixHint = computed(() => (prefix.value.startsWith('/') ? '' : 'A path prefix starts with /.'));
const host = ref('hooks.exämple.net');
 
const hostHint = computed(() => (/[^\x00-\x7f]/.test(host.value) ? 'Write international names in Punycode (xn--…); the server refuses others.' : ''));
const dialog = ref<HTMLDialogElement | null>(null);

onMounted(() => {
  captureStatus.value = sample.status;
});
onBeforeUnmount(() => {
  captureStatus.value = null;
});
</script>

<template>
  <div class="patterns">
    <p class="patterns__banner label">
      Pattern page · synthetic sample data · development builds only
    </p>

    <section
      v-if="show('requests')"
      class="screen"
      aria-label="Requests"
    >
      <GroupBand
        :groups="groups"
        :selected="filter"
        :not-recorded="globalTotal"
        @select="filter = $event"
      />
      <div class="screen__work">
        <RequestSlips
          :requests="shown"
          :selected="selected"
          :waiting="waiting.length"
          :fresh="fresh"
          @select="selected = $event"
          @show-waiting="showWaiting"
        />
        <RequestDetailView :request="current" />
      </div>
    </section>

    <section
      v-if="show('groups')"
      class="sheet"
      aria-labelledby="groups-title"
    >
      <div class="sheet__head">
        <h2
          id="groups-title"
          class="sheet__title"
        >
          Groups
        </h2>
        <p class="sheet__lede">
          Groups are matched in this order. The first group whose path prefix and host match takes the request, also when it is stopped
          or at its limit. Drag a group, or use the arrow keys on its handle, to change the order.
        </p>
        <div class="sheet__tools">
          <button
            type="button"
            class="button button--primary"
          >
            <AppIcon name="plus" />New group
          </button>
          <button
            type="button"
            class="button"
            @click="groups.forEach((g) => setState(g.id, 'running'))"
          >
            <AppIcon name="play" />Start all
          </button>
          <button
            type="button"
            class="button"
            @click="groups.forEach((g) => setState(g.id, 'stopped'))"
          >
            <AppIcon name="stop" />Stop all
          </button>
        </div>
      </div>
      <GroupBoard
        :groups="groups"
        @reorder="reorder"
        @start="setState($event, 'running')"
        @stop="setState($event, 'stopped')"
        @remove="dialog?.showModal()"
      />
      <h3 class="sheet__subtitle">
        Not recorded
      </h3>
      <p class="sheet__lede">
        Every request that was not recorded gets the same 404. These counts say why, since the server started.
      </p>
      <NotRecorded :counts="sample.notRecordedRows" />
    </section>

    <section
      v-if="show('link')"
      class="sheet"
      aria-labelledby="link-title"
    >
      <h2
        id="link-title"
        class="sheet__title"
      >
        Galley and hex
      </h2>
      <p class="sheet__lede">
        A pinned line of the galley marks its bytes in the hex view. Here line {{ linkLine + 1 }} is pinned, as after a click on it.
      </p>
      <div class="link">
        <ProofGalley
          :raw="sample.detail.raw"
          :lines="sample.detail.lines.slice(0, 8)"
          :max-chars="120"
          :initial-pin="linkLine"
        />
        <HexView
          :bytes="sample.detail.raw.subarray(0, sample.detail.headEnd)"
          :range="linkRange"
          :label="`Line ${linkLine + 1} of the head, bytes ${linkRange[0]} to ${linkRange[1] - 1}`"
          :max-bytes="256"
        />
      </div>
    </section>

    <section
      v-if="show('marks')"
      class="sheet"
      aria-labelledby="marks-title"
    >
      <h2
        id="marks-title"
        class="sheet__title"
      >
        Proof marks
      </h2>
      <ul class="marks">
        <li
          v-for="m in marks"
          :key="m.kind"
        >
          <ProofMark :kind="m.kind" /><span>{{ m.text }}</span>
        </li>
      </ul>
      <h3 class="sheet__subtitle">
        Hostile values
      </h3>
      <dl class="hostile">
        <div
          v-for="v in sample.hostileValues"
          :key="v.label"
        >
          <dt class="label">
            {{ v.label }}
          </dt>
          <dd class="mono">
            <ByteText
              :bytes="v.bytes"
              :max-chars="200"
            />
          </dd>
        </div>
      </dl>
    </section>

    <section
      v-if="show('states')"
      class="sheet"
      aria-labelledby="states-title"
    >
      <h2
        id="states-title"
        class="sheet__title"
      >
        States
      </h2>
      <div class="states">
        <div class="states__frame">
          <RequestSlips
            :requests="[]"
            :selected="null"
            :waiting="0"
          />
        </div>
        <div class="states__frame states__frame--wide">
          <RequestDetailView :request="sample.malformed" />
        </div>
      </div>
    </section>

    <section
      v-if="show('form')"
      class="sheet"
      aria-labelledby="form-title"
    >
      <h2
        id="form-title"
        class="sheet__title"
      >
        Group settings
      </h2>
      <form
        class="form"
        @submit.prevent
      >
        <label class="field">
          <span class="field__label">Path prefix</span>
          <input
            v-model="prefix"
            class="input mono"
            :aria-invalid="prefixHint ? 'true' : 'false'"
            aria-describedby="prefix-hint"
          >
          <span
            id="prefix-hint"
            class="field__hint"
            :class="{ 'field__hint--error': prefixHint }"
          >{{ prefixHint || 'Starts with /. No ?, # or %.' }}</span>
        </label>
        <label class="field">
          <span class="field__label">Host</span>
          <input
            v-model="host"
            class="input mono"
            aria-describedby="host-hint"
          >
          <span
            id="host-hint"
            class="field__hint"
            :class="{ 'field__hint--note': hostHint }"
          >{{ hostHint || 'Empty matches every host.' }}</span>
        </label>
        <label class="field field--narrow">
          <span class="field__label">Limit</span>
          <input
            class="input mono"
            type="number"
            value="25"
            min="1"
          >
          <span class="field__hint">Requests per capture window.</span>
        </label>
        <label class="field field--narrow">
          <span class="field__label">Response status</span>
          <input
            class="input mono"
            type="number"
            value="200"
            min="200"
            max="599"
          >
          <span class="field__hint">200 to 599.</span>
        </label>
        <label class="field field--full">
          <span class="field__label">Response body</span>
          <textarea
            v-model="body"
            class="input"
            aria-describedby="body-hint"
          />
          <span
            id="body-hint"
            class="field__hint"
          >{{ size(bodyBytes) }} of 64 KiB, sent as UTF-8.</span>
        </label>
        <div class="form__actions">
          <button
            type="submit"
            class="button button--primary"
          >
            Save group
          </button>
          <button
            type="button"
            class="button"
          >
            Cancel
          </button>
        </div>
      </form>
    </section>

    <dialog
      ref="dialog"
      class="dialog"
      aria-labelledby="dialog-title"
    >
      <form
        method="dialog"
        class="dialog__body"
      >
        <h2
          id="dialog-title"
          class="dialog__title"
        >
          Delete /hooks/stripe?
        </h2>
        <p>The group and its <strong>25 captured requests</strong> are deleted. This cannot be undone.</p>
        <div class="form__actions">
          <button
            value="delete"
            class="button button--danger"
          >
            <AppIcon name="trash" />Delete group and requests
          </button>
          <button
            value="cancel"
            class="button"
            autofocus
          >
            Keep it
          </button>
        </div>
      </form>
    </dialog>
  </div>
</template>

<style scoped>
.patterns__banner {
  padding: var(--space-1) var(--space-5);
  color: var(--ink-2);
  border-bottom: 1px solid var(--rule);
}

.screen {
  display: flex;
  flex-direction: column;
  height: calc(100vh - var(--header-height) - 1.75rem);
  min-height: 40rem;
}

.screen__work {
  display: grid;
  grid-template-columns: var(--slips-width) minmax(0, 1fr);
  flex: 1;
  min-height: 0;
}

.sheet {
  display: grid;
  gap: var(--space-4);
  padding: var(--space-7) var(--space-6);
  border-top: var(--rule-strong) solid var(--ink);
}

.sheet__head {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  gap: var(--space-2) var(--space-6);
  align-items: end;
}

.sheet__title {
  font-size: var(--size-display);
  font-weight: 800;
  letter-spacing: -0.02em;
}

.sheet__subtitle {
  margin-top: var(--space-5);
  font-weight: 800;
  text-transform: uppercase;
  letter-spacing: var(--tracking-label);
}

.sheet__lede {
  max-width: 70ch;
  color: var(--ink-2);
}

.sheet__head .sheet__lede {
  grid-column: 1;
}

.sheet__tools {
  display: flex;
  gap: var(--space-2);
  grid-column: 2;
  grid-row: 1 / span 2;
}

.link {
  display: grid;
  gap: var(--space-4);
}

.marks {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(18rem, 1fr));
  gap: var(--space-3) var(--space-6);
}

.marks li {
  display: flex;
  gap: var(--space-3);
  align-items: flex-start;
}

.hostile {
  display: grid;
  gap: var(--space-3);
  max-width: 60rem;
}

.hostile > div {
  display: grid;
  grid-template-columns: 16rem minmax(0, 1fr);
  gap: var(--space-4);
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--rule);
  background: var(--sheet);
}

.hostile dt {
  color: var(--ink-2);
}

.states {
  display: grid;
  grid-template-columns: var(--slips-width) minmax(0, 1fr);
  gap: var(--space-5);
}

.states__frame {
  display: flex;
  height: 26rem;
  border: 1px solid var(--rule);
  background: var(--stock);
}

.states__frame > * {
  flex: 1;
}

.form {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: var(--space-5);
  max-width: 60rem;
}

.field {
  grid-column: span 2;
}

.field--narrow {
  grid-column: span 1;
}

.field--full {
  grid-column: 1 / -1;
}

.form__actions {
  display: flex;
  gap: var(--space-2);
  grid-column: 1 / -1;
}

.dialog {
  max-width: 32rem;
  padding: 0;
  border: var(--rule-strong) solid var(--ink);
  color: var(--ink);
  background: var(--stock);
  box-shadow: var(--shadow-lift);
}

.dialog::backdrop {
  background: rgb(17 20 22 / 0.45);
}

.dialog__body {
  display: grid;
  gap: var(--space-4);
  padding: var(--space-5);
}

.dialog__title {
  font-size: var(--size-base);
  font-weight: 800;
}

@media (max-width: 64rem) {
  .screen {
    height: auto;
  }

  .screen__work {
    grid-template-columns: minmax(0, 1fr);
  }

  .sheet {
    padding: var(--space-6) var(--space-4);
  }

  .sheet__head,
  .states {
    grid-template-columns: minmax(0, 1fr);
  }

  .sheet__tools {
    grid-column: 1;
    grid-row: auto;
    flex-wrap: wrap;
  }

  .hostile > div {
    grid-template-columns: minmax(0, 1fr);
  }

  .form {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
</style>
