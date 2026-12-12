// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { mount } from '@vue/test-utils';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { defineComponent, h, ref, type Ref } from 'vue';
import { usePoll } from './poll';

function setVisibility(state: 'visible' | 'hidden') {
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => state });
  document.dispatchEvent(new Event('visibilitychange'));
}

function host(load: (s: AbortSignal) => Promise<void>, paused?: Ref<boolean>) {
  let api: { refresh: () => Promise<void> } | undefined;
  const w = mount(
    defineComponent({
      setup() {
        api = usePoll(load, { paused, interval: 1000 });
        return () => h('div');
      },
    }),
  );
  return { w, refresh: () => api?.refresh() };
}

describe('usePoll', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    setVisibility('visible');
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('loads at once and then after each interval, never two at a time', async () => {
    let open = 0;
    let most = 0;
    const load = vi.fn(async () => {
      open++;
      most = Math.max(most, open);
      await new Promise((r) => setTimeout(r, 1500));
      open--;
    });
    host(load);
    expect(load).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1500 + 1000);
    expect(load).toHaveBeenCalledTimes(2);
    expect(most).toBe(1);
  });

  it('asks nothing while the tab is hidden and loads when it shows again', async () => {
    const load = vi.fn(async () => {});
    host(load);
    await vi.advanceTimersByTimeAsync(0);
    setVisibility('hidden');
    await vi.advanceTimersByTimeAsync(5000);
    expect(load).toHaveBeenCalledTimes(1);
    setVisibility('visible');
    await vi.advanceTimersByTimeAsync(0);
    expect(load).toHaveBeenCalledTimes(2);
  });

  it('waits while paused and loads when the pause ends', async () => {
    const load = vi.fn(async () => {});
    const paused = ref(false);
    host(load, paused);
    await vi.advanceTimersByTimeAsync(0);
    paused.value = true;
    await vi.advanceTimersByTimeAsync(5000);
    expect(load).toHaveBeenCalledTimes(1);
    paused.value = false;
    await vi.advanceTimersByTimeAsync(0);
    expect(load).toHaveBeenCalledTimes(2);
  });

  it('cancels a load on its way when a refresh comes, and when the component goes', async () => {
    const signals: AbortSignal[] = [];
    const load = vi.fn((s: AbortSignal) => {
      signals.push(s);
      return new Promise<void>(() => {});
    });
    const { w, refresh } = host(load);
    void refresh();
    expect(signals[0]?.aborted).toBe(true);
    expect(load).toHaveBeenCalledTimes(2);
    w.unmount();
    expect(signals[1]?.aborted).toBe(true);
    await vi.advanceTimersByTimeAsync(5000);
    expect(load).toHaveBeenCalledTimes(2);
  });
});
