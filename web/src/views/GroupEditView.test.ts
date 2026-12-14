// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { flushPromises, mount } from '@vue/test-utils';
import { afterEach, describe, expect, it } from 'vitest';
import { createMemoryHistory } from 'vue-router';
import App from '../App.vue';
import { toBase64 } from '../api/client';
import { utf8 } from '../lib/bytes';
import { createAppRouter } from '../router';
import { status } from '../stores/status';
import { apiGroup, apiStatus, fakeApi, json, type Answer, type Call } from '../testing/api';

const markup = '<img src=x onerror=alert(1)>';

function server(group: ReturnType<typeof apiGroup>, special: (c: Call) => Answer | undefined = () => undefined) {
  return fakeApi((c) => {
    const own = special(c);
    if (own) return own;
    if (c.url === '/api/status') return json(200, apiStatus());
    if (c.url === '/api/groups') return c.method === 'GET' ? json(200, { groups: [group] }) : json(201, { group, capture_updated: true });
    if (c.url === `/api/groups/${group.id}`) return c.method === 'GET' ? json(200, group) : json(200, { group, capture_updated: true });
    return json(404, { error: { code: 'not_found', message: 'not found' } });
  });
}

async function at(path: string) {
  const router = createAppRouter(createMemoryHistory());
  await router.push(path);
  const w = mount(App, { global: { plugins: [router] }, attachTo: document.body });
  await flushPromises();
  return { w, router };
}

afterEach(() => {
  document.body.replaceChildren();
  status.value = null;
});

function sent(calls: Call[], method: string) {
  const c = calls.find((x) => x.method === method && x.url.startsWith('/api/groups'));
  return c ? JSON.parse(c.body ?? '') : undefined;
}

describe('GroupEditView', () => {
  it('creates a group with every setting and returns to the list with a notice', async () => {
    const { calls } = server(apiGroup({ id: 9, path_prefix: '/new' }));
    const { w, router } = await at('/groups/new');
    await w.find('input.input').setValue('/new');
    await w.find('#host').setValue('a.example.net');
    await w.find('textarea').setValue('{"ok":true}\n');
    await w.find('form').trigger('submit');
    await flushPromises();
    expect(sent(calls, 'POST')).toEqual({
      path_prefix: '/new',
      host: 'a.example.net',
      limit: 25,
      response: { responder: 'static', status: 200, headers: [], body: toBase64(utf8('{"ok":true}\n')) },
    });
    expect(router.currentRoute.value.name).toBe('groups');
    expect(w.find('.notice--done').text()).toContain('Created /new.');
    expect(document.activeElement).toBe(w.find('#groups-title').element);
  });

  it('loads a group with hostile values as text and saves every setting back', async () => {
    const group = apiGroup({
      id: 3,
      path_prefix: `/${markup}`,
      host: 'a.example.net',
      response: { responder: 'static', status: 202, headers: [{ name: 'X-Note', value: markup }], body: toBase64(utf8(markup)) },
    });
    const { calls } = server(group);
    const { w } = await at('/groups/3');
    expect(document.activeElement).toBe(w.find('#group-title').element);
    expect(w.find('img').exists()).toBe(false);
    expect(w.find('h1').text()).toBe(`Group /${markup} on a.example.net`);
    expect((w.find('textarea').element as HTMLTextAreaElement).value).toBe(markup);
    await w.find('form').trigger('submit');
    await flushPromises();
    expect(sent(calls, 'PUT')).toEqual({
      path_prefix: `/${markup}`,
      host: 'a.example.net',
      limit: 25,
      response: { responder: 'static', status: 202, headers: [{ name: 'X-Note', value: markup }], body: toBase64(utf8(markup)) },
    });
  });

  it('keeps a body with CRLF byte for byte instead of putting it into a text field', async () => {
    const body = utf8('a\r\nb');
    const { calls } = server(apiGroup({ id: 3, response: { responder: 'static', status: 200, headers: [], body: toBase64(body) } }));
    const { w } = await at('/groups/3');
    expect(w.find('textarea').exists()).toBe(false);
    expect(w.text()).toContain('carriage returns');
    expect(w.find('.hex').text()).toMatch(/61\s*0d\s*0a\s*62/);
    await w.find('form').trigger('submit');
    await flushPromises();
    expect(sent(calls, 'PUT').response.body).toBe(toBase64(body));
  });

  it('keeps a body that is not valid UTF-8 byte for byte', async () => {
    const body = new Uint8Array([0x61, 0xff, 0xfe, 0x00, 0x62]);
    const { calls } = server(apiGroup({ id: 3, response: { responder: 'static', status: 200, headers: [], body: toBase64(body) } }));
    const { w } = await at('/groups/3');
    expect(w.find('textarea').exists()).toBe(false);
    await w.find('form').trigger('submit');
    await flushPromises();
    expect(sent(calls, 'PUT').response.body).toBe(toBase64(body));
  });

  it('replaces a kept body with text only when asked', async () => {
    const { calls } = server(apiGroup({ id: 3, response: { responder: 'static', status: 200, headers: [], body: toBase64(new Uint8Array([0xff])) } }));
    const { w } = await at('/groups/3');
    expect(w.text()).toContain('not valid UTF-8');
    const replace = w.findAll('button').find((b) => b.text().includes('Replace with text'));
    await replace?.trigger('click');
    await w.find('textarea').setValue('ok');
    await w.find('form').trigger('submit');
    await flushPromises();
    expect(sent(calls, 'PUT').response.body).toBe(toBase64(utf8('ok')));
  });

  it('suggests Punycode for an international host and takes it over only on request', async () => {
    server(apiGroup({ id: 9 }));
    const { w } = await at('/groups/new');
    await w.find('#host').setValue('bücher.example');
    expect(w.find('#host-hint').text()).toContain('Punycode');
    expect((w.find('#host').element as HTMLInputElement).value).toBe('bücher.example');
    expect(w.find('.edit__suggestion').text()).toContain('xn--bcher-kva.example');
    await w.find('.edit__suggestion button').trigger('click');
    expect((w.find('#host').element as HTMLInputElement).value).toBe('xn--bcher-kva.example');
  });

  it('adds and removes headers, with hints after the rules of the server', async () => {
    const { calls } = server(apiGroup({ id: 9 }));
    const { w } = await at('/groups/new');
    const add = () => w.findAll('button').find((b) => b.text().includes('Add header'));
    await add()?.trigger('click');
    await flushPromises();
    expect(document.activeElement).toBe(w.find('input[aria-label="Name of header 1"]').element);
    await w.find('input[aria-label="Name of header 1"]').setValue('Content-Length');
    await w.find('input[aria-label="Value of header 1"]').setValue('5');
    expect(w.find('.edit__row-hint').text()).toContain('sets no Content-Length');
    await w.find('input[aria-label="Name of header 1"]').setValue('Content-Type');
    expect(w.find('.edit__row-hint').text()).toBe('');
    await add()?.trigger('click');
    await w.find('button[aria-label="Remove header 2"]').trigger('click');
    await w.find('form').trigger('submit');
    await flushPromises();
    expect(sent(calls, 'POST').response.headers).toEqual([{ name: 'Content-Type', value: '5' }]);
  });

  it('sends no header for a row left empty', async () => {
    const { calls } = server(apiGroup({ id: 9 }));
    const { w } = await at('/groups/new');
    await w.findAll('button').find((b) => b.text().includes('Add header'))?.trigger('click');
    await w.find('form').trigger('submit');
    await flushPromises();
    expect(sent(calls, 'POST').response.headers).toEqual([]);
  });

  it('shows the refusal of the server and stays on the form', async () => {
    server(apiGroup({ id: 9 }), (c) => (c.method === 'POST' ? json(400, { error: { code: 'invalid', message: 'path prefix must start with /' } }) : undefined));
    const { w, router } = await at('/groups/new');
    await w.find('input.input').setValue('nope');
    expect(w.find('#prefix-hint').text()).toContain('starts with /');
    await w.find('form').trigger('submit');
    await flushPromises();
    expect(router.currentRoute.value.name).toBe('group-new');
    expect(w.find('.notice--error').text()).toContain('The server refused the settings: path prefix must start with /.');
  });

  it('asks before leaving with changes, and stays when told to', async () => {
    server(apiGroup({ id: 9 }));
    const { w, router } = await at('/groups/new');
    await w.find('input.input').setValue('/changed');
    const leaving = router.push('/groups');
    await flushPromises();
    const dialog = w.find('dialog');
    expect(dialog.attributes('open')).toBeDefined();
    await dialog.find('[data-answer="no"]').trigger('click');
    await leaving;
    expect(router.currentRoute.value.name).toBe('group-new');
    const again = router.push('/groups');
    await flushPromises();
    await w.find('dialog [data-answer="yes"]').trigger('click');
    await again;
    expect(router.currentRoute.value.name).toBe('groups');
  });

  it('leaves without a question when nothing changed', async () => {
    server(apiGroup({ id: 3 }));
    const { w, router } = await at('/groups/3');
    await router.push('/groups');
    await flushPromises();
    expect(router.currentRoute.value.name).toBe('groups');
    expect(w.find('dialog[open]').exists()).toBe(false);
  });

  it('shows the settings of the group in the address, also when going from one group straight to another', async () => {
    const groups: Record<string, ReturnType<typeof apiGroup>> = {
      '/api/groups/1': apiGroup({ id: 1, path_prefix: '/one' }),
      '/api/groups/2': apiGroup({ id: 2, path_prefix: '/two' }),
    };
    const { calls } = server(apiGroup({ id: 1, path_prefix: '/one' }), (c) => {
      const g = groups[c.url];
      return g ? (c.method === 'GET' ? json(200, g) : json(200, { group: g, capture_updated: true })) : undefined;
    });
    const { w, router } = await at('/groups/1');
    expect((w.find('#prefix').element as HTMLInputElement).value).toBe('/one');
    await router.push('/groups/2');
    await flushPromises();
    expect((w.find('#prefix').element as HTMLInputElement).value).toBe('/two');
    await w.find('form').trigger('submit');
    await flushPromises();
    expect(calls.find((c) => c.method === 'PUT')?.url).toBe('/api/groups/2');
    expect(sent(calls, 'PUT').path_prefix).toBe('/two');
  });

  it('starts empty on the new group after a group, and asks before dropping changes on the way', async () => {
    server(apiGroup({ id: 1, path_prefix: '/one' }));
    const { w, router } = await at('/groups/1');
    await w.find('#prefix').setValue('/changed');
    const going = router.push('/groups/new');
    await flushPromises();
    expect(w.find('dialog').attributes('open')).toBeDefined();
    await w.find('dialog [data-answer="yes"]').trigger('click');
    await going;
    await flushPromises();
    expect(router.currentRoute.value.name).toBe('group-new');
    expect((w.find('#prefix').element as HTMLInputElement).value).toBe('/');
  });

  it('asks before dropping changes when going from one group straight to another', async () => {
    const groups: Record<string, ReturnType<typeof apiGroup>> = {
      '/api/groups/1': apiGroup({ id: 1, path_prefix: '/one' }),
      '/api/groups/2': apiGroup({ id: 2, path_prefix: '/two' }),
    };
    server(apiGroup({ id: 1 }), (c) => (groups[c.url] ? json(200, groups[c.url]) : undefined));
    const { w, router } = await at('/groups/1');
    await w.find('#prefix').setValue('/changed');
    const going = router.push('/groups/2');
    await flushPromises();
    expect(w.find('dialog').attributes('open')).toBeDefined();
    await w.find('dialog [data-answer="no"]').trigger('click');
    await going;
    expect(router.currentRoute.value.path).toBe('/groups/1');
    expect((w.find('#prefix').element as HTMLInputElement).value).toBe('/changed');
  });

  it('names each field by its label alone and describes it by its hint', async () => {
    server(apiGroup({ id: 9 }));
    const { w } = await at('/groups/new');
    for (const id of ['prefix', 'host', 'limit', 'status']) {
      const input = w.find(`#${id}`);
      expect(input.element.closest('label'), id).toBeNull();
      expect(w.find(`label[for="${id}"]`).exists(), id).toBe(true);
      expect(w.find(`#${input.attributes('aria-describedby')}`).exists(), id).toBe(true);
    }
  });

  it('says when the group does not exist', async () => {
    server(apiGroup({ id: 3 }));
    const { w } = await at('/groups/77');
    expect(w.text()).toContain('There is no group with this ID.');
  });

  it('keeps the groups link active on the pages of a group', async () => {
    server(apiGroup({ id: 3 }));
    const { w } = await at('/groups/3');
    expect(w.findAll('nav a').map((a) => a.classes('shell__link--active'))).toEqual([false, true, false]);
  });
});
