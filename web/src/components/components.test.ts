// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { flushPromises, mount, RouterLinkStub } from '@vue/test-utils';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { nextTick } from 'vue';
import { createMemoryHistory } from 'vue-router';
import { createAppRouter } from '../router';
import { utf8 } from '../lib/bytes';
import type { GroupView, RequestDetail, RequestSlip } from '../model';
import ByteText from './ByteText';
import GroupBoard from './GroupBoard.vue';
import GroupTile from './GroupTile.vue';
import MarkedBytes from './MarkedBytes';
import ProofGalley from './ProofGalley.vue';
import ProofMark from './ProofMark.vue';
import RequestSlips from './RequestSlips.vue';

const cp = (...xs: number[]) => String.fromCodePoint(...xs);
const markup = '<img src=x onerror=alert(1)><script>alert(2)</script>';

const group = (id: number, pathPrefix: string, host = ''): GroupView => ({
  id,
  pathPrefix,
  host,
  state: 'running',
  captured: 1,
  limit: 25,
  windowStarted: '2026-12-12T13:58:02.114207Z',
  stored: 1,
  notRecorded: [],
});

const slip = (id: string, target: Uint8Array | null): RequestSlip => ({
  id,
  received: '2026-12-12T14:06:58.208311Z',
  group: '/',
  method: utf8('GET'),
  target,
  size: 10,
  tags: [],
});

describe('ByteText', () => {
  it('shows markup as text and creates no element from it', () => {
    const w = mount(ByteText, { props: { bytes: utf8(markup) } });
    expect(w.text()).toBe(markup);
    expect(w.find('img').exists()).toBe(false);
    expect(w.find('script').exists()).toBe(false);
  });

  it('shows bidirectional and zero-width characters as markers and keeps them out of the text', () => {
    const w = mount(ByteText, { props: { bytes: utf8(`a${cp(0x202e)}b${cp(0x200b)}c`) } });
    expect(w.findAll('.bytes__mark').map((m) => m.text())).toEqual(['RLO', 'ZWSP']);
    expect(w.text()).not.toMatch(new RegExp(`[${cp(0x202e)}${cp(0x200b)}]`));
  });

  it('says when a value could not be read', () => {
    expect(mount(ByteText, { props: { bytes: null } }).text()).toBe('not read');
  });

  it('ends a long value in a cut that says how much it hides', () => {
    const w = mount(ByteText, { props: { bytes: utf8('x'.repeat(5000)), maxChars: 10 } });
    expect(w.find('.bytes__cut').text()).toBe('4.9 KiB more');
  });
});

describe('GroupTile', () => {
  it('shows a hostile host and prefix as text', () => {
    const w = mount(GroupTile, { props: { group: group(1, markup, `${markup}.example.net`) } });
    expect(w.find('img').exists()).toBe(false);
    expect(w.text()).toContain(markup);
  });

  it('shows a dash for a stopped group, which has no capture window', () => {
    const w = mount(GroupTile, { props: { group: { ...group(1, '/a'), state: 'stopped', captured: null, windowStarted: null } } });
    expect(w.find('.tile__captured').text()).toBe('–');
    expect(w.text()).toContain('Stopped');
  });

  it('marks the group on / with no host as the catch-all', () => {
    expect(mount(GroupTile, { props: { group: group(1, '/') } }).text()).toContain('catch-all');
    expect(mount(GroupTile, { props: { group: group(1, '/', 'a.example.net') } }).text()).not.toContain('catch-all');
  });
});

describe('GroupBoard', () => {
  const groups = [group(1, '/a'), group(2, '/b'), group(3, '/')];
  const stubs = { global: { stubs: { RouterLink: RouterLinkStub } } };

  it('moves a group with the arrow keys on its handle and announces the move', async () => {
    const w = mount(GroupBoard, { props: { groups }, ...stubs });
    const handles = w.findAll('.board__handle');
    await handles[0]?.trigger('keydown', { key: 'ArrowDown' });
    expect(w.emitted('reorder')?.[0]).toEqual([[2, 1, 3]]);
    expect(w.find('[aria-live]').text()).toBe('/a moved to position 2 of 3.');
    await handles[2]?.trigger('keydown', { key: 'ArrowLeft' });
    expect(w.emitted('reorder')?.[1]).toEqual([[1, 3, 2]]);
  });

  it('does not move a group past either end', async () => {
    const w = mount(GroupBoard, { props: { groups }, ...stubs });
    const handles = w.findAll('.board__handle');
    await handles[0]?.trigger('keydown', { key: 'ArrowUp' });
    await handles[2]?.trigger('keydown', { key: 'ArrowDown' });
    expect(w.emitted('reorder')).toBeUndefined();
  });

  it('names the position in the label of each handle', () => {
    const w = mount(GroupBoard, { props: { groups }, ...stubs });
    expect(w.findAll('.board__handle').map((h) => h.attributes('aria-label'))).toEqual([
      'Move /a, position 1 of 3',
      'Move /b, position 2 of 3',
      'Move /, position 3 of 3',
    ]);
  });

  it('moves a group with buttons, without dragging or keys, and disables them at the ends', async () => {
    const w = mount(GroupBoard, { props: { groups }, ...stubs });
    const up = w.findAll('button[aria-label$=" up"]');
    const down = w.findAll('button[aria-label$=" down"]');
    expect(up[0]?.attributes('disabled')).toBeDefined();
    expect(down[2]?.attributes('disabled')).toBeDefined();
    await down[0]?.trigger('click');
    expect(w.emitted('reorder')?.[0]).toEqual([[2, 1, 3]]);
    await up[2]?.trigger('click');
    expect(w.emitted('reorder')?.[1]).toEqual([[1, 3, 2]]);
    expect(w.find('[aria-live]').text()).toBe('/ moved to position 2 of 3.');
  });

  it('moves a dragged group to where it is dropped and says when dragging starts and ends', async () => {
    const w = mount(GroupBoard, { props: { groups }, ...stubs });
    const items = w.findAll('.board__item');
    await items[0]?.trigger('dragstart', { dataTransfer: { setData: () => {}, effectAllowed: '' } });
    await items[2]?.trigger('dragover');
    await items[2]?.trigger('drop');
    expect(w.emitted('reorder')?.[0]).toEqual([[2, 3, 1]]);
    expect(w.emitted('dragging')).toEqual([[true], [false]]);
  });

  it('does nothing while a change is on its way, but keeps its buttons focusable', async () => {
    const w = mount(GroupBoard, { props: { groups, busy: true }, ...stubs });
    await w.findAll('.board__handle')[0]?.trigger('keydown', { key: 'ArrowDown' });
    await w.findAll('button[aria-label$=" down"]')[0]?.trigger('click');
    await w.find('button[aria-label="Stop /a"]').trigger('click');
    await w.find('button[aria-label="Delete /a"]').trigger('click');
    expect(w.emitted('reorder')).toBeUndefined();
    expect(w.emitted('stop')).toBeUndefined();
    expect(w.emitted('remove')).toBeUndefined();
    const stop = w.find('button[aria-label="Stop /a"]');
    expect(stop.attributes('disabled')).toBeUndefined();
    expect(stop.attributes('aria-disabled')).toBe('true');
  });

  it('starts and stops with one button, which stays the same element when the state changes', async () => {
    const w = mount(GroupBoard, { props: { groups }, ...stubs });
    const before = w.find('button[aria-label="Stop /a"]').element;
    await w.find('button[aria-label="Stop /a"]').trigger('click');
    expect(w.emitted('stop')?.[0]).toEqual([1]);
    await w.setProps({ groups: [{ ...group(1, '/a'), state: 'stopped', captured: null, windowStarted: null }, group(2, '/b'), group(3, '/')] });
    const after = w.find('button[aria-label="Start /a"]');
    expect(after.element).toBe(before);
    await after.trigger('click');
    expect(w.emitted('start')?.[0]).toEqual([1]);
  });

  it('says how many were recorded in the window when more than are stored, and what the last window recorded for a stopped group', () => {
    const w = mount(GroupBoard, { props: { groups: [{ ...group(1, '/a'), captured: 25, stored: 3 }, { ...group(2, '/b'), state: 'limit', captured: 25, stored: 3, windowStarted: null }, group(3, '/')] }, ...stubs });
    expect(w.findAll('.board__facts span:first-child').map((f) => f.text())).toEqual([
      '25 recorded in the window, 3 stored',
      '25 recorded in the last window, 3 stored',
      '1 stored',
    ]);
  });

  it('asks to empty a group, and cannot when nothing is stored or a change is on its way', async () => {
    const w = mount(GroupBoard, { props: { groups: [group(1, '/a'), { ...group(2, '/b'), stored: 0 }] }, ...stubs });
    await w.find('button[aria-label="Empty /a"]').trigger('click');
    expect(w.emitted('empty')).toEqual([[1]]);
    const none = w.find('button[aria-label="Empty /b"]');
    expect(none.attributes('aria-disabled')).toBe('true');
    await none.trigger('click');
    await w.setProps({ busy: true });
    await w.find('button[aria-label="Empty /a"]').trigger('click');
    expect(w.emitted('empty')).toHaveLength(1);
  });

  it('shows since when the capture window runs, in UTC', () => {
    const w = mount(GroupBoard, { props: { groups }, ...stubs });
    expect(w.find('.board__since').text()).toBe('window since 2026-12-12 13:58 UTC');
  });

  it('links to the settings of each group', () => {
    const w = mount(GroupBoard, { props: { groups }, ...stubs });
    expect(w.findAllComponents(RouterLinkStub).map((l) => l.props('to'))).toEqual([
      { name: 'group', params: { id: '1' } },
      { name: 'group', params: { id: '2' } },
      { name: 'group', params: { id: '3' } },
    ]);
  });
});

describe('RequestSlips', () => {
  const requests = [slip('3', utf8('/c')), slip('2', utf8(markup)), slip('1', null)];
  let mounted: ReturnType<typeof mount> | undefined;
  afterEach(() => mounted?.unmount());

  it('steps with J and K and ignores keys typed into a field', async () => {
    mounted = mount(RequestSlips, { props: { requests, selected: '3', waiting: 0 }, attachTo: document.body, global: { plugins: [createAppRouter(createMemoryHistory())] } });
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'j' }));
    expect(mounted.emitted('select')?.[0]).toEqual(['2', 'key']);
    await mounted.setProps({ selected: '2' });
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'k' }));
    expect(mounted.emitted('select')?.[1]).toEqual(['3', 'key']);

    const input = document.createElement('input');
    document.body.append(input);
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'j', bubbles: true }));
    expect(mounted.emitted('select')).toHaveLength(2);
    input.remove();
  });

  it('shows a hostile target as text and a request without one as malformed', () => {
    mounted = mount(RequestSlips, { props: { requests: [slip('2', utf8(markup)), { ...slip('1', null), method: null }], selected: null, waiting: 0 }, global: { plugins: [createAppRouter(createMemoryHistory())] } });
    expect(mounted.find('img').exists()).toBe(false);
    expect(mounted.text()).toContain(markup);
    expect(mounted.text()).toContain('Malformed request');
  });

  it('holds new requests behind a button instead of moving the list', async () => {
    mounted = mount(RequestSlips, { props: { requests, selected: '3', waiting: 3 }, global: { plugins: [createAppRouter(createMemoryHistory())] } });
    const button = mounted.find('.slips__waiting');
    expect(button.text()).toBe('3 new requests');
    await button.trigger('click');
    expect(mounted.emitted('showWaiting')).toHaveLength(1);
  });
});

describe('RequestSlips selection', () => {
  const requests = [slip('4', utf8('/d')), slip('3', utf8('/c')), slip('2', utf8(markup)), slip('1', null)];
  let mounted: ReturnType<typeof mount> | undefined;
  afterEach(() => mounted?.unmount());
  const plugins = () => [createAppRouter(createMemoryHistory())];

  it('offers no boxes unless the list can be ticked', () => {
    mounted = mount(RequestSlips, { props: { requests, selected: null, waiting: 0 }, global: { plugins: plugins() } });
    expect(mounted.find('input').exists()).toBe(false);
    expect(mounted.find('.slips__keys').text()).not.toContain('X');
  });

  it('puts a real checkbox beside each link, never inside it, labelled by ID and time and no captured byte', () => {
    mounted = mount(RequestSlips, { props: { requests, selected: null, waiting: 0, checked: [] }, global: { plugins: plugins() } });
    const boxes = mounted.findAll('input[type="checkbox"]');
    expect(boxes).toHaveLength(4);
    expect(mounted.find('a input').exists()).toBe(false);
    expect(boxes[0]?.element.parentElement).toBe(mounted.findAll('a.slip')[0]?.element.parentElement);
    const labels = boxes.map((b) => b.attributes('aria-label') ?? '');
    expect(labels[0]).toMatch(/^Select request 4, \d\d:\d\d:\d\d\.\d{3} UTC$/);
    expect(labels.join()).not.toContain('img');
    expect(mounted.find('.slips__keys').text()).toContain('X select');
  });

  it('reports a click and a Shift click, and shows the state it is given, also when the page refuses', async () => {
    mounted = mount(RequestSlips, { props: { requests, selected: null, waiting: 0, checked: ['3'] }, global: { plugins: plugins() } });
    const boxes = mounted.findAll<HTMLInputElement>('input[type="checkbox"]');
    expect(boxes.map((b) => b.element.checked)).toEqual([false, true, false, false]);
    await boxes[0]?.trigger('click');
    await boxes[2]?.trigger('click', { shiftKey: true });
    expect(mounted.emitted('check')).toEqual([['4', false], ['2', true]]);
    // The page did not tick them: the boxes go back to its state.
    await nextTick();
    expect(boxes.map((b) => b.element.checked)).toEqual([false, true, false, false]);
  });

  it('toggles the open request with X, and not while typing in a field', () => {
    mounted = mount(RequestSlips, { props: { requests, selected: '3', waiting: 0, checked: [] }, attachTo: document.body, global: { plugins: plugins() } });
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'x' }));
    expect(mounted.emitted('check')).toEqual([['3', false]]);
    const input = document.createElement('input');
    document.body.append(input);
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'x', bubbles: true }));
    expect(mounted.emitted('check')).toHaveLength(1);
    input.remove();
  });

  it('takes the keys while a box of the list has the focus', () => {
    mounted = mount(RequestSlips, { props: { requests, selected: '3', waiting: 0, checked: [] }, attachTo: document.body, global: { plugins: plugins() } });
    const box = mounted.find('input[type="checkbox"]').element;
    for (const k of ['x', 'j']) box.dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true }));
    expect(mounted.emitted('check')).toEqual([['3', false]]);
    expect(mounted.emitted('select')).toEqual([['2', 'key']]);
  });

  it('ignores the keys behind an open question', () => {
    mounted = mount(RequestSlips, { props: { requests, selected: '3', waiting: 0, checked: [] }, attachTo: document.body, global: { plugins: plugins() } });
    const dialog = document.createElement('dialog');
    const button = document.createElement('button');
    dialog.append(button);
    document.body.append(dialog);
    dialog.showModal();
    for (const k of ['x', 'j', 'k']) button.dispatchEvent(new KeyboardEvent('keydown', { key: k, bubbles: true }));
    expect(mounted.emitted('check')).toBeUndefined();
    expect(mounted.emitted('select')).toBeUndefined();
    dialog.remove();
  });

  it('ignores X without an open request or without boxes', () => {
    mounted = mount(RequestSlips, { props: { requests, selected: null, waiting: 0, checked: [] }, global: { plugins: plugins() } });
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'x' }));
    mounted.unmount();
    mounted = mount(RequestSlips, { props: { requests, selected: '3', waiting: 0 }, global: { plugins: plugins() } });
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'x' }));
    expect(mounted.emitted('check')).toBeUndefined();
  });

  it('shows the bar with what can be done, and nothing while nothing is ticked', async () => {
    mounted = mount(RequestSlips, { props: { requests, selected: null, waiting: 2, checked: [] }, global: { plugins: plugins() } });
    expect(mounted.find('.slips__bar').exists()).toBe(false);
    await mounted.setProps({ checked: ['3', '1'] });
    const bar = mounted.find('.slips__bar');
    expect(bar.text()).toContain('2 selected');
    const tools = bar.findAll('button').map((b) => b.text());
    expect(tools).toEqual(['Select all 4 loaded', 'Clear', 'Delete…']);
    for (const b of bar.findAll('button')) await b.trigger('click');
    expect(mounted.emitted('checkAll')).toHaveLength(1);
    expect(mounted.emitted('clear')).toHaveLength(1);
    expect(mounted.emitted('delete')).toHaveLength(1);
    // The bar sits after the list and the waiting button stays at the top, so that neither moves the other.
    const html = mounted.html();
    expect(html.indexOf('slips__waiting')).toBeLessThan(html.indexOf('<ol'));
    expect(html.indexOf('<ol')).toBeLessThan(html.indexOf('slips__bar'));
  });

  it('keeps the focus when the bar or its purpose goes', async () => {
    mounted = mount(RequestSlips, { props: { requests, selected: '3', waiting: 0, checked: ['3'] }, attachTo: document.body, global: { plugins: plugins() } });
    const [all, clear] = mounted.findAll<HTMLButtonElement>('.slips__bar button');
    all?.element.focus();
    // Everything is ticked: the button stays, so that the focus does, and
    // does nothing more.
    await mounted.setProps({ checked: ['4', '3', '2', '1'] });
    expect(document.activeElement).toBe(all?.element);
    expect(all?.attributes('aria-disabled')).toBe('true');
    await all?.trigger('click');
    expect(mounted.emitted('checkAll')).toBeUndefined();
    clear?.element.focus();
    await clear?.trigger('click');
    await mounted.setProps({ checked: [] });
    expect(document.activeElement?.getAttribute('href')).toContain('/requests/3');
  });

  it('does not delete over 1,000 selected, and says so', async () => {
    const ids = Array.from({ length: 1001 }, (_, i) => String(i + 1));
    mounted = mount(RequestSlips, { props: { requests, selected: null, waiting: 0, checked: ids }, global: { plugins: plugins() } });
    const del = mounted.findAll('.slips__bar button').at(-1);
    expect(del?.attributes('aria-disabled')).toBe('true');
    expect(mounted.find('.slips__bar').text()).toContain('At most 1,000 can be deleted at a time.');
    await del?.trigger('click');
    expect(mounted.emitted('delete')).toBeUndefined();
    await mounted.setProps({ checked: ids.slice(1) });
    await mounted.findAll('.slips__bar button').at(-1)?.trigger('click');
    expect(mounted.emitted('delete')).toHaveLength(1);
  });

  it('does not delete while a deletion is under way', async () => {
    mounted = mount(RequestSlips, { props: { requests, selected: null, waiting: 0, checked: ['1'], deleteBusy: true }, global: { plugins: plugins() } });
    await mounted.findAll('.slips__bar button').at(-1)?.trigger('click');
    expect(mounted.emitted('delete')).toBeUndefined();
  });
});

describe('ProofGalley', () => {
  it('names line endings, flags a bare LF and writes notes as text', async () => {
    const raw = utf8(`Host: a\r\nX: ${markup}\n`);
    const w = mount(ProofGalley, {
      props: {
        raw,
        lines: [
          { start: 0, end: 7, terminator: 'crlf', notes: [] },
          { start: 9, end: raw.length - 1, terminator: 'lf', notes: [{ kind: 'conflict', title: 'Bare line feed.', text: markup }] },
        ],
      },
    });
    expect(w.findAll('.galley__ending').map((e) => e.text())).toEqual(['CRLF', 'LF']);
    expect(w.find('.galley__ending--bare').exists()).toBe(true);
    expect(w.find('img').exists()).toBe(false);
    expect(w.find('.galley__note').text()).toContain(markup);

    await w.findAll('.galley__row')[1]?.trigger('click');
    expect(w.emitted('pin')?.[0]).toEqual([{ line: 2, range: [9, raw.length - 1] }]);
    await nextTick();
    expect(w.findAll('.galley__row')[1]?.attributes('aria-current')).toBe('true');
  });

  it('marks exactly the range a note is about, not the whole line', () => {
    const raw = utf8('Content-Length: 61');
    const w = mount(ProofGalley, {
      props: {
        raw,
        lines: [{ start: 0, end: raw.length, terminator: 'crlf', notes: [{ kind: 'differs', title: 'Length differs.', text: '', range: [16, 18] }] }],
      },
    });
    expect(w.find('.galley__hit--alarm').text()).toBe('61');
    expect(w.find('.galley__bytes').text()).toBe('Content-Length: 61');
  });

  it('marks every part a merged note is about, and shows decoded bytes and inner notes as text', () => {
    const raw = utf8('X: ../a/../b');
    const w = mount(ProofGalley, {
      props: {
        raw,
        lines: [
          {
            start: 0,
            end: raw.length,
            terminator: 'crlf',
            notes: [
              { kind: 'attack', title: 'Path traversal.', text: 'Found 2 times on this line.', range: [3, 6], more: [[8, 11]] },
              { kind: 'recognized', title: 'Base64.', text: '', decoded: utf8(markup) },
              { kind: 'attack', title: 'Script injection marker.', text: '', inner: true },
            ],
          },
        ],
      },
    });
    expect(w.findAll('.galley__hit--alarm').map((h) => h.text())).toEqual(['../', '../']);
    expect(w.findAll('.galley__hit--leader')).toHaveLength(1);
    expect(w.find('.note-decoded').text()).toBe(markup);
    expect(w.find('img').exists()).toBe(false);
    expect(w.findAll('.galley__note')[2]?.classes()).toContain('galley__note--inner');
  });

  it('copies a line by its offsets', async () => {
    const raw = utf8('Host: a');
    const w = mount(ProofGalley, { props: { raw, lines: [{ start: 0, end: 7, terminator: 'none', notes: [] }] } });
    await w.find('.galley__copy').trigger('click');
    expect(w.emitted('copy')?.[0]).toEqual([[0, 7], 'line 1']);
  });
});

describe('ProofMark', () => {
  it('draws a shape of its own for a recognized pattern and for an attack marker, red only for the attack', () => {
    const recognized = mount(ProofMark, { props: { kind: 'recognized' } });
    const attack = mount(ProofMark, { props: { kind: 'attack' } });
    expect(recognized.attributes('aria-label')).toBe('Recognized');
    expect(recognized.classes()).toContain('proof-mark--note');
    expect(attack.attributes('aria-label')).toBe('Attack marker');
    expect(attack.classes()).toContain('proof-mark--alarm');
    expect(recognized.html()).not.toBe(attack.html());
  });
});

describe('MarkedBytes', () => {
  it('underlines the marked parts, joins overlapping marks and keeps every byte text', () => {
    const bytes = utf8(`a=${markup}&b=\u200bx`);
    const w = mount(MarkedBytes, {
      props: {
        bytes,
        marks: [
          { range: [2, 10], alarm: false },
          { range: [6, 15], alarm: true },
          { range: [200, 300], alarm: true },
        ],
      },
    });
    expect(w.findAll('.byte-hit').map((h) => h.text())).toEqual([markup.slice(0, 13)]);
    expect(w.find('.byte-hit').classes()).toContain('byte-hit--alarm');
    expect(w.text()).toContain(markup);
    expect(w.find('img').exists()).toBe(false);
  });

  it('frames the places a search matched apart from the marks, also inside a mark', () => {
    const bytes = utf8(`x ${markup} y`);
    const w = mount(MarkedBytes, {
      props: {
        bytes,
        marks: [{ range: [2, 6], alarm: true }],
        matches: [
          [4, 8],
          [0, 1],
        ],
      },
    });
    expect(w.findAll('mark.byte-match').map((m) => m.text())).toEqual(['x', 'mg', 's']);
    expect(w.findAll('.byte-hit').map((h) => h.text())).toEqual(['<i', 'mg']);
    expect(w.text()).toBe(`x ${markup} y`);
    expect(w.find('img').exists()).toBe(false);
  });
});

describe('HexView with matches', () => {
  it('frames the matched bytes in both columns and names the frame', async () => {
    const { default: HexView } = await import('./HexView.vue');
    const w = mount(HexView, { props: { bytes: utf8('abcdef'), matches: [[1, 3]] as [number, number][] } });
    expect(w.findAll('.hex__byte.byte-match').map((c) => c.text())).toEqual(['62', '63']);
    expect(w.findAll('.hex__ascii .byte-match').map((c) => c.text())).toEqual(['b', 'c']);
    expect(w.find('.hex__label').text()).toContain('Search matches');
    const none = mount(HexView, { props: { bytes: utf8('abc') } });
    expect(none.find('.hex__label').text()).not.toContain('Search matches');
  });
});

describe('ProofGalley with matches', () => {
  it('frames the matched part of a line and keeps the leader on the first note', async () => {
    const { default: ProofGalley } = await import('./ProofGalley.vue');
    const raw = utf8('GET /a?q=union HTTP/1.1\r\nHost: a\r\n\r\n');
    const w = mount(ProofGalley, {
      props: {
        raw,
        lines: [
          { start: 0, end: 23, terminator: 'crlf' as const, notes: [{ kind: 'attack' as const, title: 'SQL.', text: 't', range: [9, 14] as [number, number] }] },
          { start: 25, end: 32, terminator: 'crlf' as const, notes: [] },
        ],
        matches: [[7, 12]] as [number, number][],
      },
    });
    expect(w.findAll('mark.byte-match').map((m) => m.text())).toEqual(['q=', 'uni']);
    expect(w.findAll('.galley__hit--leader')).toHaveLength(1);
    expect(w.find('.galley__hit--leader').text()).toBe('uni');
    // The frame lies inside the underline of the note, never around it: the
    // note is positioned for its leader, and a browser paints it over a
    // frame around it.
    expect(w.find('.galley__hit--leader mark.byte-match').text()).toBe('uni');
    expect(w.find('mark.byte-match .galley__hit').exists()).toBe(false);
  });
});

function detailOfRaw(raw: Uint8Array, over: Partial<RequestDetail> = {}): RequestDetail {
  return {
    id: '1',
    received: '2026-12-12T14:06:58.208311Z',
    peer: '192.0.2.1:1',
    // Without an address, the detail has no link and needs no router.
    client: null,
    proxy: null,
    tls: null,
    tags: [],
    group: '/',
    method: utf8('GET'),
    target: utf8('/'),
    version: utf8('HTTP/1.1'),
    decodedPath: null,
    raw,
    headEnd: raw.length,
    lines: [
      { start: 0, end: 14, terminator: 'crlf', notes: [] },
      { start: 16, end: 23, terminator: 'crlf', notes: [] },
    ],
    body: new Uint8Array(),
    bodyMarks: [],
    rawMarks: [],
    search: null,
    rawMatches: [],
    bodyMatches: [],
    malformed: false,
    notes: [],
    trailing: new Uint8Array(),
    sizes: { head: raw.length, body: 0, bodyExact: true, bodyStored: 0, trailing: 0 },
    compression: null, bodyView: { mode: 'received', modes: ['received'], total: 0, download: null },
    exports: { curl: null, curlRefused: null, curlNotes: [], curlBodyFile: null, har: null, harRefused: null, harNotes: [], raw: null },
    ...over,
  };
}

describe('RequestDetailView', () => {
  it('shows the TLS connection with the server name and protocols as text, and nothing of it for plain HTTP', async () => {
    const { default: RequestDetailView } = await import('./RequestDetailView.vue');
    const raw = utf8('GET / HTTP/1.1\r\nHost: a\r\n\r\n');
    const markup = '<img src=x onerror=alert(1)>';
    const w = mount(RequestDetailView, {
      props: {
        request: detailOfRaw(raw, {
          tls: { version: 'TLS 1.0', cipher: 'TLS_RSA_WITH_RC4_128_SHA', serverName: utf8(markup), alpn: [utf8('h2'), utf8('\u202ehttp')], ja4: null, clientHello: null },
        }),
      },
    });
    const meta = w.find('.detail__meta').text();
    expect(meta).toContain('TLS 1.0 · TLS_RSA_WITH_RC4_128_SHA');
    expect(meta).toContain(markup);
    expect(w.find('.detail__meta img').exists()).toBe(false);
    expect(w.findAll('.detail__alpn')).toHaveLength(2);
    // The separator is text: a copied list keeps it.
    expect(w.find('.detail__meta').element.textContent).toMatch(/h2, \S/);
    // A bidirectional control in a protocol is shown as a marker.
    expect(w.findAll('.detail__alpn')[1]?.text()).not.toContain('\u202e');

    expect(w.find('.detail__meta').text()).toContain('not computed');
    expect(w.find('.detail__hello').exists()).toBe(false);

    await w.setProps({ request: detailOfRaw(raw, { tls: { version: 'TLS 1.3', cipher: 'TLS_AES_128_GCM_SHA256', serverName: null, alpn: null, ja4: null, clientHello: null } }) });
    expect(w.find('.detail__meta').text()).toContain('none sent');

    await w.setProps({ request: detailOfRaw(raw) });
    expect(w.find('.detail__meta').text()).not.toContain('TLS');
  });

  it('links the JA4 fingerprint to its list and shows the ClientHello in the order of the client', async () => {
    const { default: RequestDetailView } = await import('./RequestDetailView.vue');
    const raw = utf8('GET / HTTP/1.1\r\nHost: a\r\n\r\n');
    const fp = 't13d1516h2_8daaf6152771_e5627efa2ab1';
    const router = createAppRouter(createMemoryHistory());
    const w = mount(RequestDetailView, {
      props: {
        request: detailOfRaw(raw, {
          tls: {
            version: 'TLS 1.3',
            cipher: 'TLS_AES_128_GCM_SHA256',
            serverName: null,
            alpn: null,
            ja4: fp,
            clientHello: {
              ja4R: 't13d1516h2_1301_0005',
              ja4O: 't13d1516h2_acb858a92679_18f69afefd3d',
              ja4RO: 't13d1516h2_1301_0000,0005',
              cipherSuites: [
                { code: 0x1a1a, name: null, grease: true },
                { code: 0x1301, name: 'TLS_AES_128_GCM_SHA256', grease: false },
                { code: 0xff85, name: null, grease: false },
              ],
              extensions: [{ code: 0x0000, name: 'server_name', grease: false }],
              signatureSchemes: [],
            },
          },
        }),
      },
      global: { plugins: [router] },
    });
    const link = w.find('a.detail__ja4');
    expect(link.text()).toBe(fp);
    expect(link.attributes('href')).toBe(`/requests/1?ja4=${fp}`);
    const hello = w.find('.detail__hello');
    expect(hello.find('summary').text()).toBe('ClientHello: 3 cipher suites · 1 extension · 0 signature algorithms');
    // The raw forms keep their exact text and may break after a separator.
    const forms = hello.findAll('.detail__forms dd');
    expect(forms[0]?.element.textContent?.trim()).toBe('t13d1516h2_1301_0005');
    expect(forms[2]?.element.textContent?.trim()).toBe('t13d1516h2_1301_0000,0005');
    expect(forms[2]?.findAll('wbr')).toHaveLength(4);
    const ciphers = hello.findAll('section')[0]?.findAll('li') ?? [];
    expect(ciphers.map((li) => li.element.textContent?.trim())).toEqual(['0x1a1a GREASE', '0x1301 TLS_AES_128_GCM_SHA256', '0xff85']);
    expect(ciphers[0]?.classes()).toContain('detail__code--grease');
    expect(ciphers[1]?.findAll('wbr').length).toBeGreaterThan(1);
    expect(hello.findAll('section')[2]?.text()).toContain('none');
  });

  it('shows the connection and, apart from it, what a trusted proxy reported', async () => {
    const { default: RequestDetailView } = await import('./RequestDetailView.vue');
    const raw = utf8('GET / HTTP/1.1\r\nHost: a\r\n\r\n');
    const router = createAppRouter(createMemoryHistory());
    const w = mount(RequestDetailView, { props: { request: detailOfRaw(raw, { client: '192.0.2.1' }) }, global: { plugins: [router] } });
    // Without a proxy, the peer links to every request from its address.
    const meta = () => w.find('.detail__meta');
    expect(meta().text()).toContain('Connection');
    expect(meta().text()).not.toContain('per proxy');
    expect(w.find('a.detail__peer').attributes('href')).toBe('/requests/1?client=192.0.2.1');
    // Only the address links: the filter is by address, not by connection.
    expect(w.find('a.detail__peer').text()).toBe('192.0.2.1');
    expect(meta().text()).toContain('192.0.2.1:1');
    await w.setProps({ request: detailOfRaw(raw, { peer: '[2001:db8::1]:443', client: '2001:db8::1' }) });
    expect(w.find('a.detail__peer').text()).toBe('[2001:db8::1]');
    expect(w.find('a.detail__peer').attributes('href')).toBe('/requests/1?client=2001:db8::1');
    expect(meta().text()).toContain('[2001:db8::1]:443');

    await w.setProps({
      request: detailOfRaw(raw, {
        peer: '10.0.0.5:4711',
        client: '203.0.113.9',
        proxy: { header: 'x-forwarded-for', problem: null, proto: 'https', host: 'shop.example' },
      }),
    });
    expect(w.find('a.detail__peer').exists()).toBe(false);
    expect(meta().text()).toContain('10.0.0.5:4711');
    const client = w.find('a.detail__client');
    expect(client.text()).toBe('203.0.113.9');
    expect(client.attributes('href')).toBe('/requests/1?client=203.0.113.9');
    expect(meta().text()).toContain('x-forwarded-for');
    expect(meta().text()).toContain('Scheme, per proxy');
    expect(meta().text()).toContain('Host, per proxy');
    // Scheme and host name the field they came from.
    expect(meta().text()).toContain('https · x-forwarded-proto');
    expect(meta().text()).toContain('shop.example · x-forwarded-host');

    await w.setProps({
      request: detailOfRaw(raw, { peer: '10.0.0.5:4711', client: null, proxy: { header: 'forwarded', problem: 'hidden', proto: null, host: null } }),
    });
    expect(w.find('a.detail__client').exists()).toBe(false);
    expect(meta().text()).toContain('hidden: the entry is "unknown" or an obfuscated name · forwarded');
    expect(meta().text()).not.toContain('Scheme, per proxy');

    await w.setProps({
      request: detailOfRaw(raw, { peer: '10.0.0.5:4711', client: '203.0.113.9', proxy: { header: 'forwarded', problem: null, proto: 'http', host: null } }),
    });
    expect(meta().text()).toContain('http · forwarded');
  });

  it('copies a curl command only when every character in it is visible', async () => {
    const { default: RequestDetailView } = await import('./RequestDetailView.vue');
    const writeText = vi.fn(async () => {});
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } });
    const raw = utf8('GET / HTTP/1.1\r\nHost: a\r\n\r\n');
    const exports = { curl: null, curlRefused: null, curlNotes: [], curlBodyFile: null, har: null, harRefused: null, harNotes: [], raw: null };
    const clean = "curl --http1.1 -X 'GET' --globoff --request-target '/'\\'' --url 'http://a/'";
    const w = mount(RequestDetailView, { props: { request: detailOfRaw(raw, { exports: { ...exports, curl: utf8(clean) } }) } });
    const button = w.findAll('button').find((b) => b.text() === 'Copy as curl');
    await button?.trigger('click');
    await flushPromises();
    expect(writeText).toHaveBeenCalledWith(clean);
    expect(w.find('.detail__copied').text()).toBe('Copied the curl command, rebuilt from the parsed head. Raw keeps every byte.');

    // A command that would reach a terminal with an escape sequence or a
    // line break is never copied, also when the server sent one.
    for (const hostile of ["curl -H 'X: \x1b]52;c;cm0=\x07'", "curl 'a'\nrm -rf ~", "curl '\u202e'"]) {
      writeText.mockClear();
      await w.setProps({ request: detailOfRaw(raw, { id: hostile, exports: { ...exports, curl: utf8(hostile) } }) });
      await w.findAll('button').find((b) => b.text() === 'Copy as curl')?.trigger('click');
      await flushPromises();
      expect(writeText).not.toHaveBeenCalled();
      expect(w.find('.detail__copied').text()).toBe('Not copied: the command holds characters a terminal could act on.');
    }
  });

  it('says why an export is missing, and links the downloads and the body file of the command', async () => {
    const { default: RequestDetailView } = await import('./RequestDetailView.vue');
    const raw = utf8('GET / HTTP/1.1\r\nHost: a\r\n\r\n');
    const w = mount(RequestDetailView, {
      props: {
        request: detailOfRaw(raw, {
          exports: {
            curl: null,
            curlRefused: 'No curl command: header field 1 holds control characters.',
            curlNotes: [],
            curlBodyFile: '/api/requests/1/body',
            har: '/api/requests/1/har',
            harRefused: null,
            harNotes: ['The body is not text.', 'The bytes after the request are left out.'],
            raw: '/api/requests/1/raw',
          },
        }),
      },
    });
    expect(w.findAll('button').some((b) => b.text() === 'Copy as curl')).toBe(false);
    const links = w.findAll('.detail__actions a').map((a) => [a.text(), a.attributes('href')]);
    expect(links).toEqual([
      ['Download HAR', '/api/requests/1/har'],
      ['Download raw', '/api/requests/1/raw'],
    ]);
    const rows = w.findAll('.detail__exports > div').map((d) => [d.find('dt').text(), d.find('dd').text()]);
    expect(rows).toEqual([
      ['curl', 'No curl command: header field 1 holds control characters.'],
      ['HAR', 'The body is not text. The bytes after the request are left out.'],
    ]);
    // Without a command there is no file to read the body from.
    expect(w.find('.detail__exports a').exists()).toBe(false);

    await w.setProps({
      request: detailOfRaw(raw, {
        id: '2',
        exports: { curl: utf8("curl --url 'http://a/'"), curlRefused: null, curlNotes: ['The body is not in the command.'], curlBodyFile: '/api/requests/2/body/decoded', har: null, harRefused: 'No HAR file.', harNotes: [], raw: null },
      }),
    });
    expect(w.find('.detail__exports a').attributes('href')).toBe('/api/requests/2/body/decoded');
    expect(w.find('.detail__exports dd').text()).toBe('The body is not in the command. Download the body for it.');
    expect(w.findAll('.detail__actions a')).toHaveLength(0);
  });

  it('marks the bytes of the pinned galley line in the hex view', async () => {
    const { default: RequestDetailView } = await import('./RequestDetailView.vue');
    const raw = utf8('GET / HTTP/1.1\r\nHost: a\r\n\r\n');
    const w = mount(RequestDetailView, { props: { request: detailOfRaw(raw) } });
    await w.findAll('.galley__row')[1]?.trigger('click');
    await w.findAll('[role="tab"]')[2]?.trigger('click');
    expect(w.find('.hex__label').text()).toBe('Marked: Line 2 of the head, bytes 16 to 22');
    expect(w.findAll('.hex__byte--marked').map((b) => b.text())).toEqual(['48', '6f', '73', '74', '3a', '20', '61']);
    expect(w.find('.hex__swatch--found').exists()).toBe(false);
  });

  it('shows findings: decoded bytes as text under their note, marks in the body and in the hex view', async () => {
    const { default: RequestDetailView } = await import('./RequestDetailView.vue');
    const raw = utf8('GET / HTTP/1.1\r\nHost: a\r\n\r\n');
    const body = utf8(`q=${markup}`);
    const w = mount(RequestDetailView, {
      props: {
        request: detailOfRaw(raw, {
          body,
          bodyMarks: [{ range: [2, body.length], alarm: true }],
          rawMarks: [
            { range: [16, 20], alarm: false },
            { range: [21, 22], alarm: true },
          ],
          notes: [
            { kind: 'recognized', title: 'Base64.', text: 'Decodes to readable text.', decoded: utf8(markup) },
            { kind: 'attack', title: 'Script injection marker.', text: 'At byte 0 of the decoded bytes above.', inner: true },
          ],
          sizes: { head: raw.length, body: body.length, bodyExact: true, bodyStored: body.length, trailing: 0 },
          compression: null, bodyView: { mode: 'received', modes: ['received'], total: body.length, download: null },
        }),
      },
    });
    const notes = w.findAll('.detail__notice');
    expect(notes[0]?.find('.note-decoded').text()).toBe(markup);
    expect(notes[1]?.classes()).toContain('detail__notice--inner');
    expect(notes[1]?.classes()).toContain('detail__notice--alarm');
    expect(w.find('img').exists()).toBe(false);
    await w.findAll('[role="tab"]')[3]?.trigger('click');
    expect(w.find('.byte-hit--alarm').text()).toBe(markup);
    await w.findAll('[role="tab"]')[2]?.trigger('click');
    expect(w.findAll('.hex__byte--found').map((b) => b.text())).toEqual(['48', '6f', '73', '74']);
    expect(w.findAll('.hex__byte--attack').map((b) => b.text())).toEqual(['20']);
    expect(w.find('.hex__label').text()).toContain('Attack markers');
  });
});
