<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { ApiError, captureStaleDeleteNote, captureStaleNote, deleteRequest, deleteRequests, getStatus, isAborted, listGroups, listRequests, startGroup, stopGroup, type Group, type RequestFilter, type RequestSummary } from '../api/client';
import ByteText from '../components/ByteText';
import ConfirmDialog from '../components/ConfirmDialog.vue';
import GroupBand from '../components/GroupBand.vue';
import RequestFilters from '../components/RequestFilters.vue';
import RequestPane from '../components/RequestPane.vue';
import RequestSlips from '../components/RequestSlips.vue';
import { describe, filtered, filterOf, queryOf, usesAnalysis } from '../lib/filters';
import { groupName, groupView } from '../lib/groups';
import { useAborts, useLive, type LiveKind } from '../lib/live';
import { anomalyChoices, anomalyTitle, findingChoices, findingTitle, heldCheckPage, pageSize, slipOf, tagInfo } from '../lib/requests';
import { clock, stamp } from '../lib/time';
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
// Selecting requests to delete them. The IDs are numbers, in no order; the
// anchor is the last one ticked, where a range with Shift starts.
const checked = ref<ReadonlySet<number>>(new Set());
let anchor: number | null = null;
// A question or a deletion is under way; a second click does nothing.
const deleteBusy = ref(false);
const deleteError = ref('');
// What the question names: exactly the IDs the deletion sends, as counted
// when it was asked, however the list changes while the dialog is open.
const pending = ref<{ ids: number[]; received: string | null } | null>(null);
const confirm = ref<InstanceType<typeof ConfirmDialog> | null>(null);
const slipList = ref<InstanceType<typeof RequestSlips> | null>(null);
// The call of a deletion is not cancelled when the view goes; its answer
// then finds no view to change.
let unmounted = false;
onBeforeUnmount(() => {
  unmounted = true;
});
// Every change of the list from outside a load (filter, waiting requests
// taken in, older ones added) starts a new generation; an answer that was
// asked for in an older one is dropped, because it describes a list that
// no longer exists.
let generation = 0;

// The filter from the address: the group, the search and the other
// conditions. A change of anything else in the address, such as the picked
// request, keeps the list.
// The filter is read back from its key, so that it changes only when its
// key does: a computed value tells its readers only about a change of value.
const filterKey = computed(() => JSON.stringify(filterOf(route.query)));
const filter = computed<RequestFilter>(() => JSON.parse(filterKey.value) as RequestFilter);
const group = computed(() => filter.value.group ?? null);
const narrowed = computed(() => filtered(filter.value));

const names = computed(() => new Map(groups.value.map((g) => [g.id, groupName(g)])));
function nameOf(id: number): string {
  return names.value.get(id) ?? `group ${id}`;
}

const drops = computed(() => status.value?.drops ?? []);
const views = computed(() => groups.value.map((g) => groupView(g, drops.value)));
const ungrouped = computed(() => drops.value.filter((d) => d.groupId === null).reduce((n, d) => n + d.count, 0));
const slips = computed(() => summaries.value.map((r) => slipOf(r, nameOf(r.groupId))));
const filterName = computed(() => (group.value === null ? '' : nameOf(group.value)));
const filterParts = computed(() => describe(filter.value, { group: nameOf, finding: findingTitle, anomaly: anomalyTitle, tag: (id) => tagInfo(id).name }));
const encoder = new TextEncoder();
// Requests the analysis after writing has not reached; the search and the
// filters by code skip them until it does.
const unanalyzed = computed(() => (usesAnalysis(filter.value) ? (status.value?.index?.pending ?? 0) : 0));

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
    const f = filter.value;
    const sig = merge(s);
    if (!listed.value || summaries.value.length === 0) {
      const page = await listRequests({ ...f, limit: pageSize }, sig);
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
    const heldTotal = summaries.value.length;
    // The part the list holds is read again when the groups changed, which
    // may have deleted requests, and while some of it waits for the
    // analysis, whose marks the slips show once it ran. The first needs
    // all of it, in pages one after the other; the second only the first
    // page, where the slips the analyst sees are.
    const everything = changed.includes('groups');
    const recheck = everything || summaries.value.slice(0, heldCheckPage).some((r) => !r.analyzed);
    const [above, firstPage] = await Promise.all([
      listRequests({ ...f, after: top, limit: pageSize }, sig),
      recheck ? listRequests({ ...f, before: top + 1, limit: Math.min(heldTotal, heldCheckPage) }, sig) : null,
    ]);
    let held = firstPage?.requests ?? null;
    // Whether the last page came back full: then the answer covers the list
    // only down to its last ID.
    let full = firstPage !== null && firstPage.requests.length === Math.min(heldTotal, heldCheckPage);
    while (held && everything && full && held.length < heldTotal && gen === generation) {
      const last = held.at(-1)?.id;
      if (last === undefined) break;
      const limit = Math.min(heldTotal - held.length, heldCheckPage);
      const page = await listRequests({ ...f, before: last, limit }, sig);
      held = [...held, ...page.requests];
      full = page.requests.length === limit;
    }
    if (gen !== generation) {
      // The list changed meanwhile; ask again for the list as it is now.
      refresh();
      return;
    }
    waiting.value = above.requests;
    waitingMore.value = above.nextBefore !== null;
    if (held) {
      // The answer covers the list down to its last ID when it is full;
      // anything older was not checked and stays. What it has replaces
      // what the list held, so that the marks of the analysis appear.
      const again = new Map(held.map((r) => [r.id, r]));
      const last = held.at(-1)?.id;
      const floor = full && last !== undefined ? last : 0;
      summaries.value = summaries.value.filter((r) => again.has(r.id) || r.id < floor).map((r) => again.get(r.id) ?? r);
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

watch(filterKey, () => {
  generation++;
  checked.value = new Set();
  anchor = null;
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
    void listRequests({ ...filter.value, limit: pageSize }, signal)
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
    const page = await listRequests({ ...filter.value, before: nextBefore.value, limit: pageSize }, signal);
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

// The selection loses what leaves the list: a request that was deleted, or
// that the list no longer holds, cannot be deleted from here by mistake.
watch(summaries, () => {
  if (checked.value.size === 0) return;
  const held = new Set(summaries.value.map((r) => r.id));
  const kept = [...checked.value].filter((id) => held.has(id));
  if (kept.length !== checked.value.size) checked.value = new Set(kept);
});

const checkedIds = computed(() => [...checked.value].map(String));

function check(id: string, range: boolean) {
  const n = Number(id);
  const next = new Set(checked.value);
  const at = summaries.value.findIndex((r) => r.id === n);
  // A request opened by a link need not be in the list; one that the list
  // does not show is never selected.
  if (at < 0) return;
  const from = anchor === null ? -1 : summaries.value.findIndex((r) => r.id === anchor);
  if (range && from >= 0) {
    // Everything between the last one ticked and this one, both included.
    for (const r of summaries.value.slice(Math.min(at, from), Math.max(at, from) + 1)) next.add(r.id);
  } else if (next.has(n)) {
    next.delete(n);
  } else {
    next.add(n);
  }
  anchor = n;
  checked.value = next;
}

function checkAll() {
  checked.value = new Set(summaries.value.map((r) => r.id));
}

function clearChecked() {
  checked.value = new Set();
  anchor = null;
}

// The IDs to delete are fixed when the question is asked. They are what the
// dialog counts and what the call sends, whatever the list does meanwhile.
async function askDelete(ids: number[], received: string | null = null) {
  if (deleteBusy.value || ids.length === 0) return;
  deleteBusy.value = true;
  const one = ids.length === 1 ? summaries.value.find((r) => r.id === ids[0]) : undefined;
  pending.value = { ids: [...ids], received: received ?? one?.receivedAt ?? null };
  const yes = (await confirm.value?.ask()) ?? false;
  if (!yes || unmounted) {
    deleteBusy.value = false;
    return;
  }
  const sent = pending.value.ids;
  deleteError.value = '';
  runNote.value = '';
  let message = '';
  let stale = false;
  let failed = false;
  try {
    // No signal: leaving the view must not cancel a deletion.
    const r = await (sent.length === 1 ? deleteRequest(sent[0] as number) : deleteRequests(sent));
    message = r.value === 0 ? 'The requests were already deleted.' : `Deleted ${r.value} ${r.value === 1 ? 'request' : 'requests'}.`;
    stale = !r.captureUpdated;
  } catch (err) {
    if (err instanceof ApiError && err.status === 404 && sent.length === 1) {
      // Gone already: the list should not show it either.
      message = `Request ${sent[0]} was already deleted.`;
    } else {
      failed = true;
      deleteError.value = err instanceof ApiError ? err.message : 'The requests could not be deleted.';
    }
  }
  if (unmounted) return;
  // Part of a large deletion may be gone even after an error; the list
  // loads again whatever the answer was.
  const gone = new Set(failed ? [] : sent);
  const target = nextEntry(gone);
  const openGone = props.id !== undefined && gone.has(Number(props.id));
  // Only a request the list held has a neighbour to move on to.
  const openHeld = openGone && summaries.value.some((r) => String(r.id) === props.id);
  generation++;
  summaries.value = summaries.value.filter((r) => !gone.has(r.id));
  waiting.value = waiting.value.filter((r) => !gone.has(r.id));
  checked.value = new Set([...checked.value].filter((id) => !gone.has(id)));
  if (!failed) announcement.value = message;
  if (stale) runNote.value = captureStaleDeleteNote;
  refresh();
  if (openGone) {
    void (target === null || !openHeld ? router.replace({ name: 'requests', query: route.query }) : router.replace({ name: 'request', params: { id: String(target) }, query: route.query }));
  }
  await nextTick();
  slipList.value?.focusLink(target === null ? null : String(target));
  deleteBusy.value = false;
}

// Where the focus and an open request go when `gone` leaves the list: the
// first slip that stays after the last deleted one, else the one before the
// first deleted one; null when nothing stays.
function nextEntry(gone: ReadonlySet<number>): number | null {
  const list = summaries.value;
  const at = list.flatMap((r, i) => (gone.has(r.id) ? [i] : []));
  if (at.length === 0) return null;
  const after = list.slice((at.at(-1) as number) + 1).find((r) => !gone.has(r.id));
  if (after) return after.id;
  return list.slice(0, at[0]).reverse().find((r) => !gone.has(r.id))?.id ?? null;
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
  void router.push({ path: route.path, query: queryOf({ ...filter.value, group: id }, route.query) });
}

// The form sets everything but the group, which the band sets.
function applyFilter(f: RequestFilter) {
  void router.push({ path: route.path, query: queryOf({ ...f, group: group.value }, route.query) });
}

// An empty list says why it may stay empty and where to change that: no
// group, or none running, records nothing.
const emptyText = computed(() => {
  if (!listed.value) return 'Loading requests…';
  if (narrowed.value) {
    const wait = unanalyzed.value > 0 ? ' Requests that still wait for the analysis are not searched yet.' : '';
    return `No requests match the filter.${wait}`;
  }
  if (group.value !== null) {
    const g = groups.value.find((x) => x.id === group.value);
    const recorded = (g?.window ?? g?.lastWindow)?.captured ?? 0;
    if (g && g.requests === 0 && recorded > 0) return `No requests stored in ${filterName.value}. Its ${recorded} captured ${recorded === 1 ? 'request was' : 'requests were'} deleted.`;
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
      :selected="group"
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
    <RequestFilters
      :filter="filter"
      :findings="findingChoices"
      :anomalies="anomalyChoices"
      @apply="applyFilter"
    />
    <p
      v-if="group !== null || narrowed"
      class="desk__filterbar"
    >
      <span>
        Showing <template
          v-for="(part, i) in filterParts"
          :key="i"
        ><template v-if="i > 0"> · </template>{{ part.text }}<template v-if="part.value !== undefined"> “<ByteText
          class="mono"
          :bytes="encoder.encode(part.value)"
          :max-chars="80"
        />”</template></template> only.
      </span>
      <button
        v-if="group !== null"
        type="button"
        class="desk__clear"
        @click="filterBy(null)"
      >
        Show every group
      </button>
      <button
        v-if="narrowed"
        type="button"
        class="desk__clear"
        @click="applyFilter({})"
      >
        Clear filters
      </button>
    </p>
    <p
      v-if="unanalyzed > 0"
      class="desk__note"
      role="status"
    >
      {{ unanalyzed }} {{ unanalyzed === 1 ? 'request waits' : 'requests wait' }} for the analysis; the search and the filters by tag, finding or anomaly skip {{ unanalyzed === 1 ? 'it' : 'them' }} until then.
    </p>
    <div
      v-if="bandError || listError || runError || deleteError"
      class="desk__error"
      role="alert"
    >
      <p v-if="runError">
        {{ runError }}
      </p>
      <p v-if="deleteError">
        {{ deleteError }}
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
        ref="slipList"
        :requests="slips"
        :selected="props.id ?? null"
        :waiting="waiting.length"
        :waiting-more="waitingMore"
        :fresh="fresh"
        :older="listed ? nextBefore !== null : null"
        :loading-older="loadingOlder"
        :empty-text="emptyText"
        :checked="checkedIds"
        :delete-busy="deleteBusy"
        @check="check"
        @check-all="checkAll"
        @clear="clearChecked"
        @delete="askDelete([...checked])"
        @select="select"
        @show-waiting="showWaiting"
        @older="(how) => loadOlder(how === 'key')"
      />
      <RequestPane
        v-if="props.id"
        :id="props.id"
        :group-name="nameOf"
        :delete-busy="deleteBusy"
        @delete="(id, received) => askDelete([Number(id)], received)"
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
    <ConfirmDialog
      ref="confirm"
      :title="pending && pending.ids.length === 1 ? `Delete request ${pending.ids[0]}?` : `Delete ${pending?.ids.length ?? 0} requests?`"
      :confirm="pending && pending.ids.length === 1 ? 'Delete request' : `Delete ${pending?.ids.length ?? 0} requests`"
      cancel="Keep"
      danger
    >
      <p v-if="pending && pending.ids.length === 1">
        Request <strong>{{ pending.ids[0] }}</strong>{{ pending.received ? `, received ${stamp(pending.received)},` : '' }} is deleted. This cannot be undone.
      </p>
      <p v-else-if="pending">
        <strong>{{ pending.ids.length }} requests</strong> are deleted. This cannot be undone.
      </p>
    </ConfirmDialog>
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
