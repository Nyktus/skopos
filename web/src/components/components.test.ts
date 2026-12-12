// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { mount } from '@vue/test-utils';
import { afterEach, describe, expect, it } from 'vitest';
import { nextTick } from 'vue';
import { utf8 } from '../lib/bytes';
import type { GroupView, RequestSlip } from '../model';
import ByteText from './ByteText';
import GroupBoard from './GroupBoard.vue';
import GroupTile from './GroupTile.vue';
import ProofGalley from './ProofGalley.vue';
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
  marks: [],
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

  it('marks the group on / with no host as the catch-all', () => {
    expect(mount(GroupTile, { props: { group: group(1, '/') } }).text()).toContain('catch-all');
    expect(mount(GroupTile, { props: { group: group(1, '/', 'a.example.net') } }).text()).not.toContain('catch-all');
  });
});

describe('GroupBoard', () => {
  const groups = [group(1, '/a'), group(2, '/b'), group(3, '/')];

  it('moves a group with the arrow keys on its handle and announces the move', async () => {
    const w = mount(GroupBoard, { props: { groups } });
    const handles = w.findAll('.board__handle');
    await handles[0]?.trigger('keydown', { key: 'ArrowDown' });
    expect(w.emitted('reorder')?.[0]).toEqual([[2, 1, 3]]);
    expect(w.find('[aria-live]').text()).toBe('/a moved to position 2 of 3.');
    await handles[2]?.trigger('keydown', { key: 'ArrowLeft' });
    expect(w.emitted('reorder')?.[1]).toEqual([[1, 3, 2]]);
  });

  it('does not move a group past either end', async () => {
    const w = mount(GroupBoard, { props: { groups } });
    const handles = w.findAll('.board__handle');
    await handles[0]?.trigger('keydown', { key: 'ArrowUp' });
    await handles[2]?.trigger('keydown', { key: 'ArrowDown' });
    expect(w.emitted('reorder')).toBeUndefined();
  });

  it('names the position in the label of each handle', () => {
    const w = mount(GroupBoard, { props: { groups } });
    expect(w.findAll('.board__handle').map((h) => h.attributes('aria-label'))).toEqual([
      'Move /a, position 1 of 3',
      'Move /b, position 2 of 3',
      'Move /, position 3 of 3',
    ]);
  });
});

describe('RequestSlips', () => {
  const requests = [slip('3', utf8('/c')), slip('2', utf8(markup)), slip('1', null)];
  let mounted: ReturnType<typeof mount> | undefined;
  afterEach(() => mounted?.unmount());

  it('steps with J and K and ignores keys typed into a field', async () => {
    mounted = mount(RequestSlips, { props: { requests, selected: '3', waiting: 0 }, attachTo: document.body });
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'j' }));
    expect(mounted.emitted('select')?.[0]).toEqual(['2']);
    await mounted.setProps({ selected: '2' });
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'k' }));
    expect(mounted.emitted('select')?.[1]).toEqual(['3']);

    const input = document.createElement('input');
    document.body.append(input);
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'j', bubbles: true }));
    expect(mounted.emitted('select')).toHaveLength(2);
    input.remove();
  });

  it('shows a hostile target as text and a request without one as malformed', () => {
    mounted = mount(RequestSlips, { props: { requests: [slip('2', utf8(markup)), { ...slip('1', null), method: null }], selected: null, waiting: 0 } });
    expect(mounted.find('img').exists()).toBe(false);
    expect(mounted.text()).toContain(markup);
    expect(mounted.text()).toContain('Malformed request');
  });

  it('holds new requests behind a button instead of moving the list', async () => {
    mounted = mount(RequestSlips, { props: { requests, selected: '3', waiting: 3 } });
    const button = mounted.find('.slips__waiting');
    expect(button.text()).toBe('3 new requests');
    await button.trigger('click');
    expect(mounted.emitted('showWaiting')).toHaveLength(1);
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

  it('copies a line by its offsets', async () => {
    const raw = utf8('Host: a');
    const w = mount(ProofGalley, { props: { raw, lines: [{ start: 0, end: 7, terminator: 'none', notes: [] }] } });
    await w.find('.galley__copy').trigger('click');
    expect(w.emitted('copy')?.[0]).toEqual([[0, 7], 'line 1']);
  });
});

describe('RequestDetailView', () => {
  it('marks the bytes of the pinned galley line in the hex view', async () => {
    const { default: RequestDetailView } = await import('./RequestDetailView.vue');
    const raw = utf8('GET / HTTP/1.1\r\nHost: a\r\n\r\n');
    const w = mount(RequestDetailView, {
      props: {
        request: {
          id: '1',
          received: '2026-12-12T14:06:58.208311Z',
          peer: '192.0.2.1:1',
          group: '/',
          window: null,
          method: utf8('GET'),
          target: utf8('/'),
          version: utf8('HTTP/1.1'),
          raw,
          headEnd: raw.length,
          lines: [
            { start: 0, end: 14, terminator: 'crlf', notes: [] },
            { start: 16, end: 23, terminator: 'crlf', notes: [] },
          ],
          body: new Uint8Array(),
          malformed: false,
        },
      },
    });
    await w.findAll('.galley__row')[1]?.trigger('click');
    await w.findAll('[role="tab"]')[2]?.trigger('click');
    expect(w.find('.hex__label').text()).toBe('Marked: Line 2 of the head, bytes 16 to 22');
    expect(w.findAll('.hex__byte--marked').map((b) => b.text())).toEqual(['48', '6f', '73', '74', '3a', '20', '61']);
  });
});
