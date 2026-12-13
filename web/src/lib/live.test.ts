// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { mount } from '@vue/test-utils';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { defineComponent, h, ref, type Ref } from 'vue';
import { fakeEvents, FakeEventSource } from '../testing/events';
import { eventsPath, liveMode, retryInterval, useLive, type LiveKind } from './live';

function setVisibility(state: 'visible' | 'hidden') {
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => state });
  document.dispatchEvent(new Event('visibilitychange'));
}

function host(load: (s: AbortSignal) => Promise<void>, opts: { kinds?: LiveKind[]; paused?: Ref<boolean>; active?: Ref<boolean> } = {}) {
  return mount(
    defineComponent({
      setup() {
        useLive(load, { kinds: opts.kinds ?? ['requests'], paused: opts.paused, active: opts.active, interval: 1000 });
        return () => h('div');
      },
    }),
  );
}

describe('useLive without a stream', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    setVisibility('visible');
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('falls back to asking on a timer, never two at a time, and says so', async () => {
    let open = 0;
    let most = 0;
    const load = vi.fn(async () => {
      open++;
      most = Math.max(most, open);
      await new Promise((r) => setTimeout(r, 1500));
      open--;
    });
    host(load);
    expect(liveMode.value).toBe('polling');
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

  it('starts no second load while one is on its way, and loads once more after it', async () => {
    let finish = () => {};
    let open = 0;
    let most = 0;
    const load = vi.fn(
      () =>
        new Promise<void>((r) => {
          open++;
          most = Math.max(most, open);
          finish = () => {
            open--;
            r();
          };
        }),
    );
    host(load);
    setVisibility('visible');
    await vi.advanceTimersByTimeAsync(0);
    expect(load).toHaveBeenCalledTimes(1);
    finish();
    await vi.advanceTimersByTimeAsync(0);
    expect(load).toHaveBeenCalledTimes(2);
    expect(most).toBe(1);
  });

  it('waits while paused and loads when the pause ends', async () => {
    const load = vi.fn(async () => {});
    const paused = ref(false);
    host(load, { paused });
    await vi.advanceTimersByTimeAsync(0);
    paused.value = true;
    await vi.advanceTimersByTimeAsync(5000);
    expect(load).toHaveBeenCalledTimes(1);
    paused.value = false;
    await vi.advanceTimersByTimeAsync(0);
    expect(load).toHaveBeenCalledTimes(2);
  });

  it('cancels a load on its way when a pause begins, so that its answer cannot land during the pause', async () => {
    const signals: AbortSignal[] = [];
    const load = vi.fn((s: AbortSignal) => {
      signals.push(s);
      return new Promise<void>(() => {});
    });
    const paused = ref(false);
    host(load, { paused });
    paused.value = true;
    await vi.advanceTimersByTimeAsync(0);
    expect(signals[0]?.aborted).toBe(true);
    paused.value = false;
    await vi.advanceTimersByTimeAsync(0);
    expect(load).toHaveBeenCalledTimes(2);
  });

  it('cancels a load on its way when the component goes, and asks nothing after', async () => {
    const signals: AbortSignal[] = [];
    const load = vi.fn((s: AbortSignal) => {
      signals.push(s);
      return new Promise<void>(() => {});
    });
    const w = host(load);
    w.unmount();
    expect(signals[0]?.aborted).toBe(true);
    await vi.advanceTimersByTimeAsync(5000);
    expect(load).toHaveBeenCalledTimes(1);
  });
});

describe('useLive with a stream', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    setVisibility('visible');
    fakeEvents();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('opens one stream for the tab, loads on the kinds a view shows, and stops the timer while live', async () => {
    const requests = vi.fn(async () => {});
    const groups = vi.fn(async () => {});
    host(requests, { kinds: ['requests'] });
    host(groups, { kinds: ['groups', 'status'] });
    expect(FakeEventSource.open()).toHaveLength(1);
    expect(FakeEventSource.latest()?.url).toBe(eventsPath);
    const es = FakeEventSource.current();
    es.open();
    expect(liveMode.value).toBe('live');
    await vi.advanceTimersByTimeAsync(0);
    // Mount, then the opened stream: everything loads again.
    expect(requests).toHaveBeenCalledTimes(2);
    expect(groups).toHaveBeenCalledTimes(2);

    await vi.advanceTimersByTimeAsync(10000);
    expect(requests).toHaveBeenCalledTimes(2);

    es.send('["requests"]');
    await vi.advanceTimersByTimeAsync(0);
    expect(requests).toHaveBeenCalledTimes(3);
    expect(groups).toHaveBeenCalledTimes(2);
    es.send('["status"]');
    await vi.advanceTimersByTimeAsync(0);
    expect(requests).toHaveBeenCalledTimes(3);
    expect(groups).toHaveBeenCalledTimes(3);
    // Data that is not a list of known kinds changes nothing.
    for (const data of ['', 'x', '{"requests":1}', '["<img src=x>"]', '"requests"']) es.send(data);
    await vi.advanceTimersByTimeAsync(0);
    expect(requests).toHaveBeenCalledTimes(3);
    expect(groups).toHaveBeenCalledTimes(3);
  });

  it('loads once more after a load when a change arrived during it', async () => {
    let finish = () => {};
    const load = vi.fn(() => new Promise<void>((r) => (finish = r)));
    host(load);
    const es = FakeEventSource.current();
    es.send('["requests"]');
    es.send('["requests"]');
    await vi.advanceTimersByTimeAsync(0);
    expect(load).toHaveBeenCalledTimes(1);
    finish();
    await vi.advanceTimersByTimeAsync(0);
    expect(load).toHaveBeenCalledTimes(2);
  });

  it('asks on the timer while the browser connects again, and loads everything when the stream is back', async () => {
    const load = vi.fn(async () => {});
    host(load);
    const es = FakeEventSource.current();
    es.open();
    await vi.advanceTimersByTimeAsync(0);
    const before = load.mock.calls.length;
    es.drop();
    expect(liveMode.value).toBe('polling');
    await vi.advanceTimersByTimeAsync(1000);
    expect(load.mock.calls.length).toBe(before + 1);
    // The browser connects again with the same object.
    expect(FakeEventSource.open()).toHaveLength(1);
    es.open();
    await vi.advanceTimersByTimeAsync(0);
    expect(load.mock.calls.length).toBe(before + 2);
    await vi.advanceTimersByTimeAsync(5000);
    expect(load.mock.calls.length).toBe(before + 2);
  });

  it('falls back to the timer when the server refuses the stream, and tries again later', async () => {
    const load = vi.fn(async () => {});
    host(load);
    const es = FakeEventSource.current();
    es.refuse();
    expect(es.closed).toBe(true);
    expect(liveMode.value).toBe('polling');
    await vi.advanceTimersByTimeAsync(3000);
    expect(load).toHaveBeenCalledTimes(4);
    expect(FakeEventSource.instances).toHaveLength(1);
    await vi.advanceTimersByTimeAsync(retryInterval);
    expect(FakeEventSource.instances).toHaveLength(2);
    FakeEventSource.current().open();
    expect(liveMode.value).toBe('live');
  });

  it('gives the connection back while the tab is hidden', async () => {
    const load = vi.fn(async () => {});
    host(load);
    const first = FakeEventSource.current();
    first.open();
    setVisibility('hidden');
    expect(first.closed).toBe(true);
    expect(FakeEventSource.open()).toHaveLength(0);
    setVisibility('visible');
    expect(FakeEventSource.open()).toHaveLength(1);
    expect(FakeEventSource.latest()).not.toBe(first);
  });

  it('closes the stream when the last view goes, and opens none for an inactive view', async () => {
    const a = host(vi.fn(async () => {}));
    const b = host(vi.fn(async () => {}));
    a.unmount();
    expect(FakeEventSource.open()).toHaveLength(1);
    b.unmount();
    expect(FakeEventSource.open()).toHaveLength(0);

    const active = ref(false);
    const load = vi.fn(async () => {});
    host(load, { active });
    expect(FakeEventSource.open()).toHaveLength(0);
    expect(load).not.toHaveBeenCalled();
    active.value = true;
    await vi.advanceTimersByTimeAsync(0);
    expect(FakeEventSource.open()).toHaveLength(1);
    expect(load).toHaveBeenCalledTimes(1);
    active.value = false;
    await vi.advanceTimersByTimeAsync(0);
    expect(FakeEventSource.open()).toHaveLength(0);
  });
});
