<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { ApiError, captureStaleNote, getStatus, isAborted, listGroups, listRequests, startGroup, stopGroup, type Group, type RequestSummary } from '../api/client';
import GroupBand from '../components/GroupBand.vue';
import RequestPane from '../components/RequestPane.vue';
import RequestSlips from '../components/RequestSlips.vue';
import { groupName, groupView } from '../lib/groups';
import { useAborts, useLive, type LiveKind } from '../lib/live';
import { maxHeldCheck, pageSize, slipOf } from '../lib/requests';
import { clock } from '../lib/time';
import { status } from '../stores/status';

// The captured requests: the band of groups, each a filter, with the count
// of what was not recorded; the list of requests, newest first; and the
// request picked from it. The request and the filter live in the address,
// so that a link opens them and the back button returns. New requests wait
// behind a button, so that the list never moves while the analyst reads.
const props = defineProps<{ id?: string }>();

const route = useRoute();
const router = useRouter();
const signal = useAborts();

const groups = ref<Group[]>([]);
const bandError = ref('');
const summaries = ref<RequestSummary[]>([]);
const nextBefore = ref<number | null>(null);
const listed = ref(false);
const listError = ref('');
const waiting = ref<RequestSummary[]>([]);
const waitingMore = ref(false);
const fresh = ref<string[]>([]);
const loadingOlder = ref(false);
// The group being started or stopped from the band, and what came of it.
const running = ref<number | null>(null);
const runNote = ref('');
const runError = ref('');
// What a screen reader hears: a step with the keys and new arrivals. It
// names the request by its ID, time and group, never by captured bytes.
const announcement = ref('');
// Every change of the list from outside a load (filter, waiting requests
// taken in, older ones added) starts a new generation; an answer that was
// asked for in an older one is dropped, because it describes a list that
// no longer exists.
let generation = 0;

// The group filter from the address, in the canonical form of an ID.
const filter = computed<number | null>(() => {
  const g = route.query.group;
  if (typeof g !== 'string' || !/^[1-9]\d{0,15}$/.test(g)) return null;
  const n = Number(g);
  return Number.isSafeInteger(n) ? n : null;
});

const names = computed(() => new Map(groups.value.map((g) => [g.id, groupName(g)])));
function nameOf(id: number): string {
  return names.value.get(id) ?? `group ${id}`;
}

const drops = computed(() => status.value?.drops ?? []);
const views = computed(() => groups.value.map((g) => groupView(g, drops.value)));
const ungrouped = computed(() => drops.value.filter((d) => d.groupId === null).reduce((n, d) => n + d.count, 0));
const slips = computed(() => summaries.value.map((r) => slipOf(r, nameOf(r.groupId))));
const filterName = computed(() => (filter.value === null ? '' : nameOf(filter.value)));

// The band: groups and counts together, so that the counts belong to the
// groups. It waits while a group is started or stopped from it, so that an
// answer from before the change cannot land after it.
useLive(
  async (s) => {
    const [g, st] = await Promise.all([listGroups(s), getStatus(s)]);
    groups.value = g;
    status.value = st;
    bandError.value = '';
  },
  {
    kinds: ['groups', 'requests', 'status'],
    paused: computed(() => running.value !== null),
    onError: (err) => {
      bandError.value = err instanceof ApiError ? err.message : 'The groups could not be loaded.';
    },
  },
);

function merge(signal1: AbortSignal) {
  return AbortSignal.any([signal1, signal]);
}

// The list. The first load fills it; after that, a change of requests only
// counts what arrived above its top, and a change of the groups, which may
// have deleted requests, reads the part the list holds again without
// adding anything new to it.
const { refresh } = useLive(
  async (s, changed: LiveKind[]) => {
    const gen = generation;
    const group = filter.value;
    const sig = merge(s);
    if (!listed.value || summaries.value.length === 0) {
      const page = await listRequests({ group, limit: pageSize }, sig);
      if (gen !== generation) return;
      // Requests that arrive in an empty list show at once: nothing can
      // move under the reader.
      if (listed.value) fresh.value = page.requests.map((r) => String(r.id));
      summaries.value = page.requests;
      nextBefore.value = page.nextBefore;
      waiting.value = [];
      waitingMore.value = false;
      listed.value = true;
      listError.value = '';
      return;
    }
    const top = summaries.value[0]?.id ?? 0;
    const heldLimit = Math.min(summaries.value.length, maxHeldCheck);
    const [above, held] = await Promise.all([
      listRequests({ group, after: top, limit: pageSize }, sig),
      changed.includes('groups') ? listRequests({ group, before: top + 1, limit: heldLimit }, sig) : null,
    ]);
    if (gen !== generation) {
      // The list changed meanwhile; ask again for the list as it is now.
      refresh();
      return;
    }
    waiting.value = above.requests;
    waitingMore.value = above.nextBefore !== null;
    if (held) {
      // The answer covers the list down to its last ID when it is full;
      // anything older was not checked and stays.
      const keep = new Set(held.requests.map((r) => r.id));
      const last = held.requests.at(-1)?.id;
      const floor = held.requests.length === heldLimit && last !== undefined ? last : 0;
      summaries.value = summaries.value.filter((r) => keep.has(r.id) || r.id < floor);
    }
    listError.value = '';
  },
  {
    kinds: ['requests', 'groups'],
    onError: (err) => {
      listError.value = err instanceof ApiError ? err.message : 'The requests could not be loaded.';
    },
  },
);

watch(filter, () => {
  generation++;
  listed.value = false;
  summaries.value = [];
  nextBefore.value = null;
  waiting.value = [];
  waitingMore.value = false;
  fresh.value = [];
  refresh();
});

function showWaiting() {
  const gen = ++generation;
  if (waitingMore.value) {
    // More arrived than were counted: the list starts again at the top.
    // The old list stays until the new one is there.
    const known = new Set(summaries.value.map((r) => r.id));
    void listRequests({ group: filter.value, limit: pageSize }, signal)
      .then((page) => {
        if (gen !== generation) return;
        fresh.value = page.requests.filter((r) => !known.has(r.id)).map((r) => String(r.id));
        summaries.value = page.requests;
        nextBefore.value = page.nextBefore;
        waiting.value = [];
        waitingMore.value = false;
        listError.value = '';
      })
      .catch((err: unknown) => {
        if (gen !== generation || isAborted(err)) return;
        listError.value = err instanceof ApiError ? err.message : 'The requests could not be loaded.';
      });
    return;
  }
  const known = new Set(summaries.value.map((r) => r.id));
  const taken = waiting.value.filter((r) => !known.has(r.id));
  fresh.value = taken.map((r) => String(r.id));
  summaries.value = [...taken, ...summaries.value];
  waiting.value = [];
}

watch(
  () => waiting.value.length,
  (n, before) => {
    if (n > before) announcement.value = `${n}${waitingMore.value ? '+' : ''} new ${n === 1 && !waitingMore.value ? 'request' : 'requests'} waiting above the list.`;
  },
);

async function loadOlder(selectNext = false) {
  if (loadingOlder.value || nextBefore.value === null) return;
  loadingOlder.value = true;
  const gen = ++generation;
  try {
    const page = await listRequests({ group: filter.value, before: nextBefore.value, limit: pageSize }, signal);
    if (gen !== generation) return;
    const known = new Set(summaries.value.map((r) => r.id));
    summaries.value = [...summaries.value, ...page.requests.filter((r) => !known.has(r.id))];
    nextBefore.value = page.nextBefore;
    const first = page.requests[0];
    if (selectNext && first) select(String(first.id), 'key');
  } catch (err) {
    if (gen === generation) listError.value = err instanceof ApiError ? err.message : 'Older requests could not be loaded.';
  } finally {
    loadingOlder.value = false;
  }
}

// A click goes into the history, so that the back button returns to the
// request before; stepping with the keys from one request to the next
// replaces the entry, so that it does not take fifty steps back to leave.
function select(id: string, how: 'click' | 'key') {
  const to = { name: 'request', params: { id }, query: route.query };
  if (how === 'key') {
    const r = summaries.value.find((x) => String(x.id) === id);
    if (r) announcement.value = `Request ${id}, ${clock(r.receivedAt)} UTC, ${nameOf(r.groupId)}.`;
  }
  // The first step from the bare list goes into the history as well, so
  // that the back button returns to the list.
  void (how === 'click' || !props.id ? router.push(to) : router.replace(to));
}

// Starting and stopping from the band works as on the groups page: one at a
// time, the answer replaces the group, and a change that capturing did not
// take over is a success with a note.
async function run(id: number, start: boolean) {
  if (running.value !== null) return;
  const g = groups.value.find((x) => x.id === id);
  running.value = id;
  runNote.value = '';
  runError.value = '';
  try {
    const r = await (start ? startGroup(id, signal) : stopGroup(id, signal));
    groups.value = groups.value.map((x) => (x.id === id ? r.value : x));
    const name = g ? groupName(g) : `Group ${id}`;
    announcement.value = `${name} ${start ? 'started' : 'stopped'}.`;
    if (!r.captureUpdated) runNote.value = captureStaleNote;
  } catch (err) {
    if (isAborted(err)) return;
    runError.value = err instanceof ApiError && err.status === 404 ? 'The group no longer exists.' : err instanceof ApiError ? err.message : 'The group could not be changed.';
  } finally {
    running.value = null;
  }
}

function filterBy(id: number | null) {
  const query = { ...route.query };
  if (id === null) delete query.group;
  else query.group = String(id);
  void router.push({ path: route.path, query });
}

// An empty list says why it may stay empty and where to change that: no
// group, or none running, records nothing.
const emptyText = computed(() => {
  if (!listed.value) return 'Loading requests…';
  if (filter.value !== null) {
    const g = groups.value.find((x) => x.id === filter.value);
    if (g && !g.running) return `No requests captured in ${filterName.value}. The group is stopped; start it on the Groups page to record.`;
    return `No requests captured in ${filterName.value} yet. They appear here as they arrive.`;
  }
  if (groups.value.length === 0) return 'No requests captured yet. Nothing is recorded without a group; create one on the Groups page.';
  if (!groups.value.some((g) => g.running)) return 'No requests captured yet. No group is running, so nothing is recorded; start one on the Groups page.';
  return 'No requests captured yet. Requests appear here as they arrive.';
});
</script>

<template>
  <div class="desk">
    <h1
      v-if="!props.id"
      class="visually-hidden"
    >
      Captured requests
    </h1>
    <GroupBand
      :groups="views"
      :selected="filter"
      :not-recorded="ungrouped"
      :busy="running"
      can-run
      @select="filterBy"
      @run="run"
    />
    <p
      v-if="runNote"
      class="desk__note"
      role="status"
    >
      {{ runNote }}
    </p>
    <p
      v-if="filter !== null"
      class="desk__filterbar"
    >
      Showing {{ filterName }} only.
      <button
        type="button"
        class="desk__clear"
        @click="filterBy(null)"
      >
        Show every group
      </button>
    </p>
    <div
      v-if="bandError || listError || runError"
      class="desk__error"
      role="alert"
    >
      <p v-if="runError">
        {{ runError }}
      </p>
      <p v-if="listError">
        {{ listError }}
      </p>
      <p v-if="bandError && bandError !== listError">
        {{ bandError }}
      </p>
    </div>
    <p
      class="visually-hidden"
      role="status"
    >
      {{ announcement }}
    </p>
    <div class="desk__work">
      <RequestSlips
        :requests="slips"
        :selected="props.id ?? null"
        :waiting="waiting.length"
        :waiting-more="waitingMore"
        :fresh="fresh"
        :older="listed ? nextBefore !== null : null"
        :loading-older="loadingOlder"
        :empty-text="emptyText"
        @select="select"
        @show-waiting="showWaiting"
        @older="(how) => loadOlder(how === 'key')"
      />
      <RequestPane
        v-if="props.id"
        :id="props.id"
        :group-name="nameOf"
      />
      <section
        v-else
        class="desk__hint"
      >
        <p v-if="slips.length > 0">
          Select a request, or press <kbd>J</kbd> for the newest.
        </p>
        <p v-else-if="listed">
          The request you select appears here.
        </p>
      </section>
    </div>
  </div>
</template>

<style scoped>
.desk {
  display: flex;
  flex-direction: column;
  height: calc(100vh - var(--header-height));
  min-height: 32rem;
}

.desk__error {
  padding: var(--space-2) var(--space-5);
  border-bottom: 1px solid var(--rule);
  font-size: var(--size-small);
  font-weight: 600;
  color: var(--proof);
  background: var(--proof-wash);
}

.desk__work {
  display: grid;
  grid-template-columns: var(--slips-width) minmax(0, 1fr);
  flex: 1;
  min-height: 0;
}

.desk__work > :last-child {
  min-height: 0;
  overflow-y: auto;
}

.desk__hint {
  display: grid;
  align-content: start;
  gap: var(--space-2);
  padding: var(--space-6);
  color: var(--ink-2);
}

.desk__note {
  padding: var(--space-2) var(--space-5);
  border-bottom: 1px solid var(--rule);
  font-size: var(--size-small);
  font-weight: 600;
  color: var(--turquoise-ink);
}

.desk__filterbar {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-1) var(--space-5);
  border-bottom: 1px solid var(--rule);
  font-size: var(--size-small);
  color: var(--ink-2);
}

.desk__clear {
  padding: var(--space-1) 0;
  border: 0;
  font-size: var(--size-small);
  font-weight: 700;
  color: var(--turquoise-ink);
  background: none;
  text-decoration: underline;
  text-underline-offset: 0.2em;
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

@media (max-width: 64rem) {
  .desk {
    height: auto;
  }

  .desk__work {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
