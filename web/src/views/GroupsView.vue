<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import { RouterLink } from 'vue-router';
import {
  ApiError,
  captureStaleDeleteNote,
  captureStaleNote,
  deleteGroup,
  emptyGroup,
  getStatus,
  isAborted,
  listGroups,
  reorderGroups,
  startAll,
  startGroup,
  stopAll,
  stopGroup,
  type Changed,
  type Group,
} from '../api/client';
import AppIcon from '../components/AppIcon.vue';
import ConfirmDialog from '../components/ConfirmDialog.vue';
import GroupBoard from '../components/GroupBoard.vue';
import NoticeList from '../components/NoticeList.vue';
import NotRecorded from '../components/NotRecorded.vue';
import { size } from '../lib/bytes';
import { groupName, groupView, notRecordedRows } from '../lib/groups';
import { takeCarried, useNotices } from '../lib/notices';
import { useAborts, useLive } from '../lib/live';
import { status } from '../stores/status';

const maxGroups = 200;

const groups = ref<Group[]>([]);
const loaded = ref(false);
const loadError = ref('');
const busy = ref(false);
const dragging = ref(false);
const asking = ref(false);
const announcement = ref('');
const deleting = ref<Group | null>(null);
const confirm = ref<InstanceType<typeof ConfirmDialog> | null>(null);
// The group being emptied, as it was when the question was asked: the count
// in the question is the count of what the answer deletes.
const emptying = ref<{ group: Group; stored: number } | null>(null);
const confirmEmpty = ref<InstanceType<typeof ConfirmDialog> | null>(null);
const board = ref<InstanceType<typeof GroupBoard> | null>(null);
// Emptying must outlive a cancelled view, so its call carries no signal; a
// late answer finds the view gone and touches nothing.
let unmounted = false;
onBeforeUnmount(() => {
  unmounted = true;
});
const title = ref<HTMLElement | null>(null);
const { notices, done, note, error, dismiss, clear } = useNotices();
const signal = useAborts();

// New data waits while a tile is dragged, a change is on its way or a
// question is open, so that nothing moves under the pointer or the answer.
const paused = computed(() => busy.value || dragging.value || asking.value);

// The pause cancels a load on its way, and its end loads again, so that a
// change never meets an answer from before it.
useLive(
  async (s) => {
    // Groups and counts in one go, so that the counts belong to the groups.
    const [g, st] = await Promise.all([listGroups(s), getStatus(s)]);
    groups.value = g;
    status.value = st;
    loaded.value = true;
    loadError.value = '';
  },
  {
    kinds: ['groups', 'requests', 'status'],
    paused,
    onError: (err) => {
      loadError.value = err instanceof ApiError ? err.message : 'The groups could not be loaded.';
    },
  },
);

onMounted(() => {
  const carried = takeCarried();
  for (const n of carried) (n.tone === 'note' ? note : done)(n.text);
  // Back from the form, the focus starts at the title, right above the
  // notice that says what was saved.
  if (carried.length > 0) title.value?.focus();
});

const drops = computed(() => status.value?.drops ?? []);
const views = computed(() => groups.value.map((g) => groupView(g, drops.value)));
const rows = computed(() => notRecordedRows(groups.value, drops.value));
const storageLine = computed(() => {
  const st = status.value?.storage;
  if (!st) return '';
  const pending = st.pending === null ? '' : `, ${size(st.pending)} on the way to the store`;
  return `Stored ${size(st.stored)} of ${size(st.limit)}${pending}.`;
});
const anyRunning = computed(() => groups.value.some((g) => g.running));
const anyStopped = computed(() => groups.value.some((g) => !g.running));

// act runs one change at a time. A change the capture role did not take
// over is a success with a note, not a failure.
async function act<T>(run: () => Promise<Changed<T>>, after?: (r: Changed<T>) => void, stale = captureStaleNote): Promise<boolean> {
  if (busy.value) return false;
  busy.value = true;
  clear();
  let ok = false;
  try {
    const r = await run();
    if (unmounted) return false;
    ok = true;
    after?.(r);
    if (!r.captureUpdated) note(stale);
  } catch (err) {
    if (isAborted(err) || unmounted) return false;
    if (err instanceof ApiError && err.status === 404) {
      note('The group no longer exists. The list is reloaded.');
    } else {
      error(err);
    }
  } finally {
    busy.value = false;
  }
  return ok;
}

function find(id: number) {
  return groups.value.find((g) => g.id === id);
}

function start(id: number) {
  const g = find(id);
  void act(
    () => startGroup(id, signal),
    (r) => {
      replace(r.value);
      if (g) announcement.value = `${g.pathPrefix} started.`;
    },
  );
}

function stop(id: number) {
  const g = find(id);
  void act(
    () => stopGroup(id, signal),
    (r) => {
      replace(r.value);
      if (g) announcement.value = `${g.pathPrefix} stopped.`;
    },
  );
}

function replace(g: Group) {
  groups.value = groups.value.map((x) => (x.id === g.id ? g : x));
}

function all(run: 'start' | 'stop') {
  void act(
    () => (run === 'start' ? startAll(signal) : stopAll(signal)),
    () => done(run === 'start' ? 'Every group was started.' : 'Every group was stopped.'),
  );
}

// The new order shows at once; the server confirms it or the list is
// reloaded. A conflict means that groups were added or removed meanwhile.
async function reorder(ids: number[]) {
  if (busy.value) return;
  const before = groups.value;
  const byId = new Map(before.map((g) => [g.id, g]));
  groups.value = ids.flatMap((id) => byId.get(id) ?? []);
  busy.value = true;
  clear();
  try {
    const r = await reorderGroups(ids, signal);
    if (!r.captureUpdated) note(captureStaleNote);
  } catch (err) {
    if (isAborted(err)) return;
    groups.value = before;
    if (err instanceof ApiError && err.status === 409) {
      note('The groups changed in the meantime, so the order was not saved. The list is reloaded; move the group again.');
    } else {
      error(err);
    }
  } finally {
    busy.value = false;
  }
}

async function remove(id: number) {
  const g = find(id);
  if (!g || busy.value) return;
  deleting.value = g;
  asking.value = true;
  const yes = (await confirm.value?.ask()) ?? false;
  asking.value = false;
  if (!yes) return;
  const name = groupName(g);
  await act(
    () => deleteGroup(id, signal),
    (r) => {
      groups.value = groups.value.filter((x) => x.id !== id);
      done(`Deleted ${name} with ${r.value} captured ${r.value === 1 ? 'request' : 'requests'}.`);
    },
    captureStaleDeleteNote,
  );
  // The tile and its buttons are gone, so the focus goes to the title of
  // the page, right above the notice that says what happened.
  title.value?.focus();
}

async function empty(id: number) {
  const g = find(id);
  if (!g || g.requests === 0 || busy.value || asking.value) return;
  emptying.value = { group: g, stored: g.requests };
  asking.value = true;
  const yes = (await confirmEmpty.value?.ask()) ?? false;
  asking.value = false;
  if (!yes) return;
  const name = groupName(g);
  const ok = await act(
    () => emptyGroup(id),
    (r) => {
      // The group stays with everything but its stored requests.
      groups.value = groups.value.map((x) => (x.id === id ? { ...x, requests: 0 } : x));
      done(`Deleted ${r.value} captured ${r.value === 1 ? 'request' : 'requests'} from ${name}.`);
    },
    captureStaleDeleteNote,
  );
  // The dialog that held the focus is gone; the button that asked, now
  // marked as having nothing to do, takes it back.
  if (ok && !unmounted) board.value?.focusEmpty(id);
}
</script>

<template>
  <section
    class="sheet groups"
    aria-labelledby="groups-title"
  >
    <div class="sheet__head">
      <h1
        id="groups-title"
        ref="title"
        class="sheet__title"
        tabindex="-1"
      >
        Groups
      </h1>
      <p class="sheet__lede">
        Groups are matched in this order. The first group whose path prefix and host match takes the request, also when it is
        stopped or at its limit. A group on <span class="mono">/</span> with no host catches every request that no group above it
        takes. Drag a group, use the arrow keys on its handle, or its arrow buttons to change the order.
      </p>
      <div class="sheet__tools">
        <RouterLink
          v-if="groups.length < maxGroups"
          class="button button--primary groups__new"
          :to="{ name: 'group-new' }"
        >
          <AppIcon name="plus" />New group
        </RouterLink>
        <button
          type="button"
          class="button"
          :class="{ 'button--waiting': busy }"
          :aria-disabled="busy || !anyStopped ? 'true' : undefined"
          :title="loaded && !anyStopped ? 'Every group runs already.' : undefined"
          @click="!busy && anyStopped && all('start')"
        >
          <AppIcon name="play" />Start all
        </button>
        <button
          type="button"
          class="button"
          :class="{ 'button--waiting': busy }"
          :aria-disabled="busy || !anyRunning ? 'true' : undefined"
          :title="loaded && !anyRunning ? 'No group runs.' : undefined"
          @click="!busy && anyRunning && all('stop')"
        >
          <AppIcon name="stop" />Stop all
        </button>
      </div>
    </div>

    <NoticeList
      :notices="notices"
      @dismiss="dismiss"
    />
    <p
      v-if="loadError"
      class="groups__error"
      role="alert"
    >
      {{ loadError }}<template v-if="loaded">
        The list shows the state of the last answer.
      </template>
    </p>

    <p
      v-if="!loaded && !loadError"
      class="groups__empty"
    >
      Loading the groups…
    </p>
    <div
      v-else-if="loaded && groups.length === 0"
      class="groups__empty"
    >
      <p>
        There are no groups yet, so no request is recorded. Every request gets the same 404 and is counted as
        <span class="mono">no_group</span> below.
      </p>
      <RouterLink
        class="button button--primary groups__new"
        :to="{ name: 'group-new' }"
      >
        <AppIcon name="plus" />Create the first group
      </RouterLink>
    </div>
    <template v-else-if="loaded">
      <p class="groups__count">
        {{ groups.length }} of {{ maxGroups }} groups{{ groups.length >= maxGroups ? ': delete one to create another.' : '' }}
      </p>
      <GroupBoard
        ref="board"
        :groups="views"
        :busy="busy"
        @reorder="reorder"
        @start="start"
        @stop="stop"
        @empty="empty"
        @remove="remove"
        @dragging="dragging = $event"
      />
    </template>

    <template v-if="status">
      <h2 class="sheet__subtitle">
        Not recorded
      </h2>
      <p class="sheet__lede">
        Every request that was not recorded gets the same 404. These counts say why, since the server started. {{ storageLine }}
      </p>
      <NotRecorded
        v-if="rows.length > 0"
        :counts="rows"
      />
      <p
        v-else
        class="groups__none"
      >
        Nothing so far: every request that arrived was recorded.
      </p>
    </template>

    <p
      class="visually-hidden"
      aria-live="polite"
    >
      {{ announcement }}
    </p>

    <ConfirmDialog
      ref="confirm"
      :title="deleting ? `Delete ${groupName(deleting)}?` : 'Delete the group?'"
      confirm="Delete group and requests"
      cancel="Keep it"
      danger
    >
      <p v-if="deleting">
        The group and its <strong>{{ deleting.requests }} captured {{ deleting.requests === 1 ? 'request' : 'requests' }}</strong> are
        deleted, with its capture windows and counts. This cannot be undone.
      </p>
    </ConfirmDialog>

    <ConfirmDialog
      ref="confirmEmpty"
      :title="emptying ? `Empty ${groupName(emptying.group)}?` : 'Empty the group?'"
      confirm="Delete requests"
      cancel="Keep them"
      danger
    >
      <p v-if="emptying">
        <strong>{{ emptying.stored }} captured {{ emptying.stored === 1 ? 'request' : 'requests' }}</strong> of
        {{ groupName(emptying.group) }} are deleted. This cannot be undone.
      </p>
      <p v-if="emptying">
        The group stays, with its settings and its place in the order. What it recorded still counts towards the limit of its
        capture window. While the group runs, requests that are on their way can still appear.
      </p>
    </ConfirmDialog>
  </section>
</template>

<style scoped>
.groups__error {
  padding: var(--space-2) var(--space-4);
  border-left: 4px solid var(--proof);
  background: var(--proof-wash);
  font-weight: 600;
}

.groups__empty {
  display: grid;
  justify-items: start;
  gap: var(--space-4);
}

.groups__empty,
.groups__none {
  max-width: 70ch;
  padding: var(--space-5) var(--space-4);
  border: 1px solid var(--rule);
  background: var(--sheet);
}

.groups__count {
  font-size: var(--size-small);
  color: var(--ink-2);
}

.groups__new {
  text-decoration: none;
}

.sheet__title:focus {
  outline: none;
}

.sheet__title:focus-visible {
  outline: 2px solid var(--ink);
}
</style>
