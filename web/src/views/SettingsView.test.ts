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

const proxies = {
  capture: { ranges: ['10.0.0.0/8', '2001:db8::/32'], header: 'x-forwarded-for', fields: ['x-forwarded-proto'] },
  ui: { ranges: [], header: 'x-forwarded-for', fields: [] },
};

// A server that keeps the settings; put answers a change differently.
function server(put: (c: Call, stored: { ja4: boolean }) => Answer | undefined = () => undefined) {
  const stored = { ja4: true, trusted_proxies: proxies };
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

  it('shows the trusted proxies of each role, which it cannot change', async () => {
    server();
    const w = await view();
    const capture = w.find('[aria-label="Trusted proxies of Capture"]');
    expect(capture.text()).toContain('10.0.0.0/8, 2001:db8::/32');
    expect(capture.text()).toContain('client from x-forwarded-for · scheme from x-forwarded-proto');
    expect(capture.text()).not.toContain('host from');
    const ui = w.find('[aria-label="Trusted proxies of Web UI"]');
    expect(ui.text()).toContain('None: every forwarding header is data.');
    expect(ui.text()).toContain('SKOPOS_UI_TRUSTED_PROXIES');
    expect(w.findAll('input').length).toBe(1);
  });

  it('leaves out a role that is not in the process', async () => {
    fakeApi(() => json(200, { ja4: true, trusted_proxies: { capture: null, ui: proxies.ui } }));
    const w = await view();
    expect(w.find('[aria-label="Trusted proxies of Capture"]').exists()).toBe(false);
    expect(w.find('[aria-label="Trusted proxies of Web UI"]').exists()).toBe(true);
  });

  it('says when the settings cannot be loaded', async () => {
    fakeApi(() => json(500, { error: { code: 'internal', message: 'internal error' } }));
    const w = await view();
    expect(w.find('[role="alert"]').text()).toBe('The settings could not be loaded.');
    expect(w.find('#setting-ja4').exists()).toBe(false);
  });
});
