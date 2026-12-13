// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { onBeforeUnmount, onMounted, ref, watch, type Ref } from 'vue';
import { isAborted } from '../api/client';

// Live updates. The server streams the kinds of data that changed
// (requests, groups, status), never the data; a view loads again through the
// API when a kind it shows changed. One stream serves the whole tab, and
// only while the tab is visible, because a browser keeps at most six
// connections to a host over HTTP/1.1 and every open stream takes one.
// Without a stream, because the server refused it or the connection broke,
// the views ask every five seconds, and the header says so.

export type LiveKind = 'requests' | 'groups' | 'status';

// connecting: no answer from the stream yet; live: the stream is open;
// polling: there is no stream, and views ask on a timer.
export type LiveMode = 'connecting' | 'live' | 'polling';

export const liveMode = ref<LiveMode>('connecting');

export const pollInterval = 5000;
// After the server refused the stream, which EventSource does not retry,
// the next try comes after this long.
export const retryInterval = 60000;

export const eventsPath = '/api/events';

interface Listener {
  kinds: LiveKind[];
  // all is true when every kind may have changed, after the stream opened.
  fire: (all: boolean, kinds: LiveKind[]) => void;
}

const listeners = new Set<Listener>();
let source: EventSource | null = null;
let retryTimer: ReturnType<typeof setTimeout> | undefined;

const known: LiveKind[] = ['requests', 'groups', 'status'];

function kindsOf(data: unknown): LiveKind[] {
  if (typeof data !== 'string') return [];
  let v: unknown;
  try {
    v = JSON.parse(data);
  } catch {
    return [];
  }
  return Array.isArray(v) ? known.filter((k) => v.includes(k)) : [];
}

function notify(all: boolean, kinds: LiveKind[]) {
  for (const l of [...listeners]) {
    if (all || l.kinds.some((k) => kinds.includes(k))) l.fire(all, kinds);
  }
}

function connect() {
  if (source || retryTimer !== undefined || listeners.size === 0 || document.visibilityState === 'hidden') return;
  const ES = globalThis.EventSource as typeof EventSource | undefined;
  if (!ES) {
    liveMode.value = 'polling';
    return;
  }
  const es = new ES(eventsPath);
  source = es;
  liveMode.value = 'connecting';
  es.onopen = () => {
    if (source !== es) return;
    liveMode.value = 'live';
    // Whatever changed while there was no stream is unknown: everything
    // loads again.
    notify(true, known);
  };
  es.addEventListener('change', (e) => {
    if (source !== es) return;
    const kinds = kindsOf((e as MessageEvent).data);
    if (kinds.length > 0) notify(false, kinds);
  });
  es.onerror = () => {
    if (source !== es) return;
    liveMode.value = 'polling';
    if (es.readyState === ES.CLOSED) {
      // Refused (too many streams, sign-in) or failed for good: the
      // browser does not try again, so the page does, later.
      es.close();
      source = null;
      retryTimer = setTimeout(() => {
        retryTimer = undefined;
        connect();
      }, retryInterval);
    }
    // Otherwise the browser connects again on its own, and the views ask
    // on their timer until it has.
  };
}

function disconnect() {
  source?.close();
  source = null;
  clearTimeout(retryTimer);
  retryTimer = undefined;
  liveMode.value = 'connecting';
}

function onVisibility() {
  if (document.visibilityState === 'hidden') {
    // A hidden tab gives its connection back.
    disconnect();
  } else {
    connect();
  }
}

function add(l: Listener) {
  if (listeners.size === 0) document.addEventListener('visibilitychange', onVisibility);
  listeners.add(l);
  connect();
}

function remove(l: Listener) {
  listeners.delete(l);
  if (listeners.size === 0) {
    document.removeEventListener('visibilitychange', onVisibility);
    disconnect();
  }
}

// resetLive closes the stream and forgets every listener. Tests use it, so
// that no stream outlives its test.
export function resetLive() {
  for (const l of [...listeners]) remove(l);
  disconnect();
}

export interface LiveOptions {
  // The kinds of data the view shows.
  kinds: LiveKind[];
  // While paused, nothing loads, and a load on its way is cancelled, so
  // that its answer cannot land in the middle of what the pause protects;
  // when the pause ends, the view loads at once.
  paused?: Ref<boolean>;
  // While inactive, the view takes no part in the stream at all, such as
  // the header on the pattern page.
  active?: Ref<boolean>;
  onError?: (err: unknown) => void;
  interval?: number;
}

// useLive runs load when the component mounts, whenever a kind it shows
// changed, when the stream opens again, when the tab shows again, and every
// interval while there is no stream; changed names the kinds that may have
// changed since the last load. Never two loads run at a time; a change
// during a load makes it run once more after it. The load on its way is
// cancelled when the component goes. refresh loads at once, as if
// everything changed.
export function useLive(load: (signal: AbortSignal, changed: LiveKind[]) => Promise<void>, options: LiveOptions) {
  const interval = options.interval ?? pollInterval;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let running: AbortController | null = null;
  let again = false;
  let stopped = false;
  let joined = false;

  // The kinds that changed since the last load began. A load for any
  // other reason (mount, timer, tab shown, pause over) may have missed
  // anything, so it counts as every kind.
  const pending = new Set<LiveKind>();
  const listener: Listener = { kinds: options.kinds, fire: (all, kinds) => void run(all ? known : kinds) };

  function schedule() {
    clearTimeout(timer);
    if (stopped) return;
    // Without a stream, ask on a timer; with one, the stream says when.
    if (liveMode.value !== 'live') timer = setTimeout(() => void run(), interval);
  }

  async function run(kinds: LiveKind[] = known) {
    clearTimeout(timer);
    if (stopped || document.visibilityState === 'hidden' || options.paused?.value || options.active?.value === false) return;
    for (const k of kinds) pending.add(k);
    if (running) {
      again = true;
      return;
    }
    const ctrl = new AbortController();
    running = ctrl;
    again = false;
    const changed = known.filter((k) => pending.has(k));
    pending.clear();
    try {
      await load(ctrl.signal, changed);
    } catch (err) {
      if (!isAborted(err)) options.onError?.(err);
    } finally {
      if (running === ctrl) running = null;
      if (again && !stopped) void run([]);
      else schedule();
    }
  }

  function onShow() {
    if (document.visibilityState === 'visible') void run();
  }

  function join() {
    if (joined || stopped) return;
    joined = true;
    add(listener);
  }

  function leave() {
    if (!joined) return;
    joined = false;
    remove(listener);
  }

  onMounted(() => {
    document.addEventListener('visibilitychange', onShow);
    if (options.active?.value !== false) join();
    void run();
  });

  onBeforeUnmount(() => {
    stopped = true;
    clearTimeout(timer);
    document.removeEventListener('visibilitychange', onShow);
    leave();
    running?.abort();
  });

  // A stream that goes away starts the timer; one that opens stops it.
  watch(liveMode, () => {
    if (!running) schedule();
  });

  if (options.paused) {
    watch(options.paused, (p) => {
      if (p) {
        running?.abort();
        running = null;
        again = false;
      } else {
        void run();
      }
    });
  }

  function refresh() {
    void run(known);
  }

  if (options.active) {
    watch(options.active, (a) => {
      if (a) {
        join();
        void run();
      } else {
        leave();
        running?.abort();
        running = null;
      }
    });
  }

  return { refresh };
}

// useAborts gives each request of a view a signal that is cancelled when the
// view goes, so that a late answer never lands in a view that is gone.
export function useAborts() {
  const ctrl = new AbortController();
  onBeforeUnmount(() => ctrl.abort());
  return ctrl.signal;
}
