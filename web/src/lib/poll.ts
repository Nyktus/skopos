// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { onBeforeUnmount, onMounted, watch, type Ref } from 'vue';
import { isAborted } from '../api/client';

export const pollInterval = 5000;

// usePoll runs load when the component mounts and then every interval while
// the tab is visible, never two at a time. A hidden tab asks nothing; when it
// becomes visible again, load runs at once. While paused is true, nothing
// runs; when it turns false, load runs at once, so that what was held back
// shows. The request in flight is cancelled when the component goes.
export function usePoll(
  load: (signal: AbortSignal) => Promise<void>,
  options: { paused?: Ref<boolean>; interval?: number; onError?: (err: unknown) => void } = {},
) {
  const interval = options.interval ?? pollInterval;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let running: AbortController | null = null;
  let stopped = false;

  function schedule() {
    clearTimeout(timer);
    if (!stopped) timer = setTimeout(() => void run(), interval);
  }

  async function run() {
    clearTimeout(timer);
    if (stopped || running || document.visibilityState === 'hidden' || options.paused?.value) return;
    const ctrl = new AbortController();
    running = ctrl;
    try {
      await load(ctrl.signal);
    } catch (err) {
      if (!isAborted(err)) options.onError?.(err);
    } finally {
      if (running === ctrl) running = null;
      schedule();
    }
  }

  function onVisibility() {
    if (document.visibilityState === 'visible') void run();
  }

  onMounted(() => {
    document.addEventListener('visibilitychange', onVisibility);
    void run();
  });

  onBeforeUnmount(() => {
    stopped = true;
    clearTimeout(timer);
    document.removeEventListener('visibilitychange', onVisibility);
    running?.abort();
  });

  if (options.paused) {
    watch(options.paused, (p) => {
      if (!p) void run();
    });
  }

  // refresh loads now, after a change. A load already on its way may have
  // left before the change, so it is cancelled.
  function refresh() {
    running?.abort();
    running = null;
    return run();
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
