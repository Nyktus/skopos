// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { flushPromises, mount } from '@vue/test-utils';
import { afterEach, describe, expect, it } from 'vitest';
import { createMemoryHistory } from 'vue-router';
import { createAppRouter } from '../router';
import { fakeApi, json, type Answer, type Call } from '../testing/api';
import SettingsView from './SettingsView.vue';

async function view() {
  const router = createAppRouter(createMemoryHistory());
  await router.push('/settings');
  const w = mount(SettingsView, { global: { plugins: [router] }, attachTo: document.body });
  await flushPromises();
  return w;
}

// A server that keeps the settings; put answers a change differently.
function server(put: (c: Call, stored: { ja4: boolean }) => Answer | undefined = () => undefined) {
  const stored = { ja4: true };
  return fakeApi((c) => {
    if (c.method === 'GET' && c.url === '/api/settings') return json(200, stored);
    if (c.method === 'PUT' && c.url === '/api/settings') {
      const own = put(c, stored);
      if (own) return own;
      stored.ja4 = (JSON.parse(c.body ?? '{}') as { ja4: boolean }).ja4;
      return json(200, { settings: stored, capture_updated: true });
    }
    return json(500, { error: { code: 'internal', message: 'internal error' } });
  });
}

afterEach(() => {
  document.body.replaceChildren();
});

describe('SettingsView', () => {
  it('shows the stored settings and saves a change at once, with every setting', async () => {
    const { calls } = server();
    const w = await view();
    const box = w.find<HTMLInputElement>('#setting-ja4');
    expect(box.element.checked).toBe(true);
    await box.setValue(false);
    await flushPromises();
    const put = calls.find((c) => c.method === 'PUT');
    expect(put?.body).toBe('{"ja4":false}');
    expect(put?.headers['content-type']).toBe('application/json');
    expect(box.element.checked).toBe(false);
    expect(w.text()).toContain('no longer computed');
  });

  it('keeps the stored value when the server refuses the change, and says why', async () => {
    server(() => json(400, { error: { code: 'invalid', message: 'every setting is required: ja4' } }));
    const w = await view();
    const box = w.find<HTMLInputElement>('#setting-ja4');
    await box.setValue(false);
    await flushPromises();
    expect(box.element.checked).toBe(true);
    expect(w.text()).toContain('Every setting is required: ja4.');
  });

  it('says when capturing did not take the change over', async () => {
    server((_, stored) => {
      stored.ja4 = false;
      return json(200, { settings: stored, capture_updated: false });
    });
    const w = await view();
    await w.find<HTMLInputElement>('#setting-ja4').setValue(false);
    await flushPromises();
    expect(w.text()).toContain('capturing did not take the change over');
  });

  it('says when the settings cannot be loaded', async () => {
    fakeApi(() => json(500, { error: { code: 'internal', message: 'internal error' } }));
    const w = await view();
    expect(w.find('[role="alert"]').text()).toBe('The settings could not be loaded.');
    expect(w.find('#setting-ja4').exists()).toBe(false);
  });
});
