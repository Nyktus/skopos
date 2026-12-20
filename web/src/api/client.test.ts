// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { apiDetail, apiGroup, apiStatus, apiSummary, bytesAnswer, fakeApi, json, text } from '../testing/api';
import {
  ApiError,
  createGroup,
  deleteGroup,
  deleteRequest,
  deleteRequests,
  emptyGroup,
  maxDeleteIDs,
  fromBase64,
  getBody,
  getMatches,
  getRequest,
  getSettings,
  getStatus,
  harPath,
  listRequests,
  listGroups,
  rawPath,
  reorderGroups,
  startAll,
  startGroup,
  stopAll,
  stopGroup,
  toBase64,
  updateGroup,
  updateSettings,
  type GroupSettings,
} from './client';

const settings: GroupSettings = {
  pathPrefix: '/hooks',
  host: 'a.example.net',
  limit: 10,
  response: { responder: 'static', status: 201, headers: [{ name: 'X-A', value: '1' }], body: new Uint8Array([0xff, 0, 0x41]) },
};

async function failure(p: Promise<unknown>): Promise<ApiError> {
  try {
    await p;
  } catch (err) {
    if (err instanceof ApiError) return err;
    throw err;
  }
  throw new Error('no error');
}

describe('API client', () => {
  it('sends every change as JSON to a relative path, with the cookies and credentials of the page and no header of its own for them', async () => {
    const { calls } = fakeApi((c) => {
      if (c.url === '/api/groups/order' || c.url.endsWith('-all')) return json(200, { capture_updated: true });
      if (c.method === 'DELETE') return json(200, { deleted_requests: 4, capture_updated: true });
      return json(200, { group: apiGroup(), capture_updated: true });
    });
    await createGroup(settings);
    await updateGroup(5, settings);
    await deleteGroup(5);
    await reorderGroups([2, 1]);
    await startGroup(5);
    await stopGroup(5);
    await startAll();
    await stopAll();
    expect(calls.map((c) => `${c.method} ${c.url}`)).toEqual([
      'POST /api/groups',
      'PUT /api/groups/5',
      'DELETE /api/groups/5',
      'PUT /api/groups/order',
      'POST /api/groups/5/start',
      'POST /api/groups/5/stop',
      'POST /api/groups/start-all',
      'POST /api/groups/stop-all',
    ]);
    for (const c of calls) {
      expect(c.headers['content-type']).toBe('application/json');
      expect(c.headers.authorization).toBeUndefined();
      expect(c.credentials).toBe('same-origin');
      expect(c.body).not.toBeNull();
    }
    // An action without data sends an empty object, which the server needs
    // as much as the type.
    expect(calls[2]?.body).toBe('{}');
    expect(calls[4]?.body).toBe('{}');
    expect(JSON.parse(calls[3]?.body ?? '')).toEqual({ ids: [2, 1] });
  });

  it('writes the settings in the members of the API, with the body as Base64', async () => {
    const { calls } = fakeApi(() => json(201, { group: apiGroup(), capture_updated: true }));
    await createGroup(settings);
    expect(JSON.parse(calls[0]?.body ?? '')).toEqual({
      path_prefix: '/hooks',
      host: 'a.example.net',
      limit: 10,
      response: { responder: 'static', status: 201, headers: [{ name: 'X-A', value: '1' }], body: '/wBB' },
    });
  });

  it('reads groups into their types, with the body as bytes', async () => {
    fakeApi(() => json(200, { groups: [apiGroup({ response: { responder: 'static', status: 200, headers: [], body: '/wBB' } })] }));
    const [g] = await listGroups();
    expect(g?.pathPrefix).toBe('/hooks');
    expect(g?.window?.captured).toBe(3);
    expect(g?.response.body).toEqual(new Uint8Array([0xff, 0, 0x41]));
  });

  it('sends GET without a body and without a content type', async () => {
    const { calls } = fakeApi(() => json(200, apiStatus()));
    await getStatus();
    expect(calls[0]?.method).toBe('GET');
    expect(calls[0]?.body).toBeNull();
    expect(calls[0]?.headers['content-type']).toBeUndefined();
  });

  it('reports a change the capture role did not take over as a success with a flag', async () => {
    fakeApi(() => json(200, { group: apiGroup(), capture_updated: false }));
    const r = await startGroup(1);
    expect(r.captureUpdated).toBe(false);
    expect(r.value.id).toBe(1);
  });

  it('takes the message of an error from the envelope of the API and makes it a sentence', async () => {
    fakeApi(() => json(409, { error: { code: 'conflict', message: 'the order must name every group exactly once' } }));
    const e = await failure(reorderGroups([1]));
    expect(e).toMatchObject({
      kind: 'http',
      status: 409,
      code: 'conflict',
      message: 'The order must name every group exactly once.',
      detail: 'the order must name every group exactly once',
    });
  });

  it('says what an internal error or an unknown item means instead of the phrase of the server', async () => {
    fakeApi(() => json(500, { error: { code: 'internal', message: 'internal error' } }));
    expect((await failure(startAll())).message).toBe('The server failed to handle the request. Its log says why.');
    fakeApi(() => json(404, { error: { code: 'not_found', message: 'not found' } }));
    expect((await failure(startGroup(3))).message).toMatch(/does not know this item/);
  });

  it('gives answers in plain text a sentence of its own, never their text', async () => {
    fakeApi(() => text(401, 'Unauthorized <script>'));
    const e = await failure(listGroups());
    expect(e.status).toBe(401);
    expect(e.message).toBe('Sign-in is required or failed. Reload the page to sign in again.');
    fakeApi(() => text(403, 'forbidden host'));
    expect((await failure(listGroups())).message).toMatch(/host name or the origin/);
    fakeApi(() => ({ status: 500, body: '{"broken', type: 'application/json' }));
    expect((await failure(listGroups())).message).toBe('The server answered with status 500.');
  });

  it('refuses an answer that is not JSON or not of the expected shape', async () => {
    fakeApi(() => text(200, '<html>'));
    expect((await failure(listGroups())).kind).toBe('invalid');
    fakeApi(() => json(200, { groups: [{ ...apiGroup(), id: '1' }] }));
    expect((await failure(listGroups())).kind).toBe('invalid');
    fakeApi(() => json(200, { groups: [{ ...apiGroup(), id: 2 ** 53 }] }));
    expect((await failure(listGroups())).kind).toBe('invalid');
    fakeApi(() => json(200, { groups: [apiGroup({ response: { responder: 'static', status: 200, headers: [], body: 'a b' } })] }));
    expect((await failure(listGroups())).kind).toBe('invalid');
  });

  it('tells a network failure from a cancelled request', async () => {
    fakeApi(() => Promise.reject(new TypeError('Failed to fetch')));
    expect((await failure(listGroups())).kind).toBe('network');
    fakeApi(() => new Promise(() => {}));
    const ctrl = new AbortController();
    const p = listGroups(ctrl.signal);
    ctrl.abort();
    expect((await failure(p)).kind).toBe('aborted');
  });

  it('puts only IDs of groups into paths', async () => {
    const { calls } = fakeApi(() => json(200, { group: apiGroup(), capture_updated: true }));
    expect((await failure(startGroup(Number.NaN))).kind).toBe('invalid');
    expect((await failure(startGroup(1.5))).kind).toBe('invalid');
    expect((await failure(startGroup(0))).kind).toBe('invalid');
    expect(calls).toEqual([]);
  });
});

describe('Base64', () => {
  it('turns every byte value there and back', () => {
    const all = new Uint8Array(256).map((_, i) => i);
    expect(fromBase64(toBase64(all))).toEqual(all);
    expect(toBase64(new Uint8Array())).toBe('');
    const big = new Uint8Array(70000).fill(0xab);
    expect(fromBase64(toBase64(big))).toEqual(big);
  });

  it('asks for lists of requests with the filter, the bounds and the limit as numbers only', async () => {
    const { calls } = fakeApi(() => json(200, { requests: [apiSummary({ id: 9 })], next_before: 9 }));
    const page = await listRequests({ group: 3, after: 7, before: 20, limit: 100 });
    await listRequests();
    expect(calls.map((c) => c.url)).toEqual(['/api/requests?group=3&before=20&after=7&limit=100', '/api/requests']);
    expect(page.nextBefore).toBe(9);
    expect(page.requests[0]?.id).toBe(9);
    for (const bad of [{ group: 0 }, { after: 1.5 }, { before: -1 }, { group: 2 ** 53 }]) {
      expect((await failure(listRequests(bad))).kind).toBe('invalid');
    }
    expect(calls).toHaveLength(2);
  });

  it('sends the search and the filters as the API names them, the term as typed', async () => {
    const { calls } = fakeApi(() => json(200, { requests: [], next_before: null }));
    await listRequests({ q: `' OR 1=1 -- &x=.*`, method: 'P\u0000ST', since: '2026-12-13T10:00:00Z', until: '', bodyMin: 0, bodyMax: null, finding: 'xss', anomaly: '' });
    const url = new URL(calls[0]?.url ?? '', 'http://ui.test');
    expect([...url.searchParams.keys()]).toEqual(['q', 'method', 'since', 'finding', 'body_min']);
    expect(url.searchParams.get('q')).toBe(`' OR 1=1 -- &x=.*`);
    expect(url.searchParams.get('method')).toBe('P\u0000ST');
    expect(url.searchParams.get('body_min')).toBe('0');
  });

  it('reads the codes of a summary and the waiting analysis of the status, and refuses another shape', async () => {
    fakeApi(() => json(200, { requests: [apiSummary({ analyzed: true, findings: ['xss'], anomalies: ['bare_lf'] })], next_before: null }));
    const page = await listRequests();
    expect(page.requests[0]).toMatchObject({ analyzed: true, findings: ['xss'], anomalies: ['bare_lf'] });
    fakeApi(() => json(200, { requests: [apiSummary({ findings: [1] })], next_before: null }));
    expect((await failure(listRequests())).kind).toBe('invalid');
    fakeApi(() => json(200, apiStatus([], { pending: 4 })));
    expect((await getStatus()).index).toEqual({ pending: 4 });
    fakeApi(() => json(200, apiStatus([], null)));
    expect((await getStatus()).index).toBeNull();
    fakeApi(() => json(200, { ...apiStatus(), index: { pending: 'x' } }));
    expect((await failure(getStatus())).kind).toBe('invalid');
  });

  it('asks the server where a term occurs and refuses a place in an unknown part', async () => {
    const { calls } = fakeApi(() => json(200, { matches: [{ in: 'body_decoded', range: [1, 4] }], count: 3 }));
    const m = await getMatches(5, 'a&b c');
    expect(calls[0]?.url).toBe('/api/requests/5/matches?q=a%26b+c');
    expect(m).toEqual({ matches: [{ in: 'body_decoded', range: [1, 4] }], count: 3 });
    fakeApi(() => json(200, { matches: [{ in: 'trailing', range: [1, 4] }], count: 1 }));
    expect((await failure(getMatches(5, 'abc'))).kind).toBe('invalid');
    expect((await failure(getMatches(0, 'abc'))).kind).toBe('invalid');
  });

  it('reads a captured request with every value as bytes, refusing spans that run backwards', async () => {
    const markup = '<script>alert(1)</script>';
    fakeApi(() => json(200, apiDetail(`GET /${markup} HTTP/1.1\r\n\r\n`)));
    const c = await getRequest(4);
    expect(new TextDecoder().decode(c.head)).toContain(markup);
    expect(c.parsed.method).toEqual([0, 3]);
    const broken = apiDetail('GET / HTTP/1.1\r\n\r\n');
    broken.parsed.target = [5, 4] as never;
    fakeApi(() => json(200, broken));
    expect((await failure(getRequest(4))).kind).toBe('invalid');
    expect((await failure(getRequest(2 ** 53))).kind).toBe('invalid');
  });

  it('reads the TLS connection, its server name and protocols as bytes, and null for plain HTTP', async () => {
    const enc = new TextEncoder();
    fakeApi(() =>
      json(200, apiDetail('GET / HTTP/1.1\r\n\r\n', {
        request: { tls: { version: 769, version_name: 'TLS 1.0', cipher_suite: 10, cipher_suite_name: 'TLS_RSA_WITH_3DES_EDE_CBC_SHA', server_name: btoa('<b>x</b>'), ja4: null } },
        alpn: [enc.encode('h2'), new Uint8Array([0, 0xff])],
      })),
    );
    const c = await getRequest(4);
    expect(c.request.tls).toMatchObject({ version: 769, versionName: 'TLS 1.0', cipherSuite: 10, cipherSuiteName: 'TLS_RSA_WITH_3DES_EDE_CBC_SHA' });
    expect(new TextDecoder().decode(c.request.tls?.serverName ?? new Uint8Array())).toBe('<b>x</b>');
    expect(c.alpn?.map((p) => Array.from(p))).toEqual([[0x68, 0x32], [0, 0xff]]);

    fakeApi(() => json(200, apiDetail('GET / HTTP/1.1\r\n\r\n')));
    const plain = await getRequest(4);
    expect(plain.request.tls).toBeNull();
    expect(plain.alpn).toBeNull();

    fakeApi(() => json(200, apiDetail('GET / HTTP/1.1\r\n\r\n', { request: { tls: { version: 'TLS 1.3' } } })));
    expect((await failure(getRequest(4))).kind).toBe('invalid');
  });

  it('reads the JA4 fingerprint and the ClientHello, and refuses a fingerprint of another form', async () => {
    const fp = 't13d1516h2_8daaf6152771_e5627efa2ab1';
    const tls = (ja4: unknown) => ({ version: 772, version_name: 'TLS 1.3', cipher_suite: 4865, cipher_suite_name: 'TLS_AES_128_GCM_SHA256', server_name: null, ja4 });
    const clientHello = {
      ja4_r: 't13d1516h2_1301_0005',
      ja4_o: 't13d1516h2_acb858a92679_18f69afefd3d',
      ja4_ro: 't13d1516h2_1301_0000,0005',
      cipher_suites: [{ code: 0x1a1a, name: null, grease: true }, { code: 0x1301, name: 'TLS_AES_128_GCM_SHA256', grease: false }],
      extensions: [{ code: 0, name: 'server_name', grease: false }],
      signature_schemes: [],
    };
    fakeApi(() => json(200, apiDetail('GET / HTTP/1.1\r\n\r\n', { request: { tls: tls(fp) }, clientHello })));
    const c = await getRequest(4);
    expect(c.request.tls?.ja4).toBe(fp);
    expect(c.clientHello?.ja4R).toBe('t13d1516h2_1301_0005');
    expect(c.clientHello?.cipherSuites).toEqual([{ code: 0x1a1a, name: null, grease: true }, { code: 0x1301, name: 'TLS_AES_128_GCM_SHA256', grease: false }]);
    expect(c.clientHello?.signatureSchemes).toEqual([]);

    for (const bad of ['<b>13d1516h2_8daaf6152771_e5627efa2ab1', `${fp} `, fp.toUpperCase(), '', 7]) {
      fakeApi(() => json(200, apiDetail('GET / HTTP/1.1\r\n\r\n', { request: { tls: tls(bad) } })));
      expect((await failure(getRequest(4))).kind).toBe('invalid');
    }
    fakeApi(() => json(200, apiDetail('GET / HTTP/1.1\r\n\r\n', { request: { tls: tls(fp) }, clientHello: { ...clientHello, extensions: [{ code: 65536, name: null, grease: false }] } })));
    expect((await failure(getRequest(4))).kind).toBe('invalid');
  });

  it('filters the list by a fingerprint and reads and saves the settings', async () => {
    const fp = 't13d1516h2_8daaf6152771_e5627efa2ab1';
    const proxies = { capture: { ranges: ['10.0.0.0/8'], header: 'x-forwarded-for', fields: ['x-forwarded-host'] }, ui: null };
    const trustedProxies = { capture: { ranges: ['10.0.0.0/8'], header: 'x-forwarded-for', fields: ['x-forwarded-host'] }, ui: null };
    const { calls } = fakeApi((c) => {
      if (c.url.startsWith('/api/requests')) return json(200, { requests: [], next_before: null });
      if (c.method === 'PUT') return json(200, { settings: { ja4: false, trusted_proxies: proxies }, capture_updated: false });
      return json(200, { ja4: true, trusted_proxies: proxies });
    });
    await listRequests({ ja4: fp });
    expect(calls[0]?.url).toBe(`/api/requests?ja4=${fp}`);
    expect(await getSettings()).toEqual({ ja4: true, trustedProxies });
    expect(await updateSettings({ ja4: false, trustedProxies })).toEqual({ value: { ja4: false, trustedProxies }, captureUpdated: false });
    expect(calls[2]).toMatchObject({ method: 'PUT', url: '/api/settings', body: '{"ja4":false}' });
    // Only the fields the server can believe for scheme and host.
    for (const fields of [['x-forwarded-port'], ['<b>'], 'x-forwarded-proto']) {
      fakeApi(() => json(200, { ja4: true, trusted_proxies: { capture: { ranges: [], header: 'x-forwarded-for', fields }, ui: null } }));
      expect((await failure(getSettings())).kind).toBe('invalid');
    }
  });

  it('reads the client and the report of a proxy, and refuses values of another form', async () => {
    const proxy = { header: 'x-forwarded-for', problem: null, proto: 'https', host: '[2001:db8::1]:8443' };
    fakeApi(() => json(200, { requests: [apiSummary({ client_addr: '2001:db8::17', proxy })], next_before: null }));
    const page = await listRequests();
    expect(page.requests[0]?.clientAddr).toBe('2001:db8::17');
    expect(page.requests[0]?.proxy).toEqual(proxy);
    for (const over of [
      { client_addr: '<b>' },
      { client_addr: 'example.com' },
      { proxy: { ...proxy, header: 'X-Forwarded-For' } },
      { proxy: { ...proxy, header: 'x forwarded' } },
      { proxy: { ...proxy, problem: 'spoofed' } },
      { proxy: { ...proxy, proto: 'javascript' } },
      { proxy: { ...proxy, host: 'a"b' } },
      { proxy: { ...proxy, host: 'a\u202eb' } },
      { client_addr: undefined },
    ]) {
      fakeApi(() => json(200, { requests: [apiSummary(over)], next_before: null }));
      expect((await failure(listRequests())).kind).toBe('invalid');
    }
    const { calls } = fakeApi(() => json(200, { requests: [], next_before: null }));
    await listRequests({ client: '2001:db8::17' });
    expect(calls[0]?.url).toBe('/api/requests?client=2001%3Adb8%3A%3A17');
  });

  it('reads the exports, the command as bytes, and refuses a refusal of another shape', async () => {
    const command = "curl -X 'GET' --url 'http://a/'";
    fakeApi(() =>
      json(200, apiDetail('GET / HTTP/1.1\r\n\r\n', {
        export: {
          curl: { command: btoa(command), refused: null, notes: ['body_file'], body_file: 'body_decoded' },
          har: { refused: { code: 'not_utf8', in: 'field', field: 2 }, notes: [] },
        },
      })),
    );
    const c = await getRequest(4);
    expect(new TextDecoder().decode(c.export.curl.command ?? new Uint8Array())).toBe(command);
    expect(c.export.curl).toMatchObject({ refused: null, notes: ['body_file'], bodyFile: 'body_decoded' });
    expect(c.export.har.refused).toEqual({ code: 'not_utf8', in: 'field', field: 2 });
    fakeApi(() =>
      json(200, apiDetail('GET / HTTP/1.1\r\n\r\n', {
        export: { curl: { command: null, refused: { code: 'unsafe', in: 'field', field: '2' }, notes: [], body_file: null }, har: { refused: null, notes: [] } },
      })),
    );
    expect((await failure(getRequest(4))).kind).toBe('invalid');
    expect(rawPath(4)).toBe('/api/requests/4/raw');
    expect(harPath(4)).toBe('/api/requests/4/har');
  });

  it('reads what was decompressed, and refuses another shape', async () => {
    const decompressed = { stages: [{ coding: 'deflate', form: 'raw', in: 10, out: 40 }], undone: 1, size: 40, ratio: 4, reason: 'truncated' };
    fakeApi(() => json(200, apiDetail('POST / HTTP/1.1\r\n\r\n', { body: { decompressed } })));
    expect((await getRequest(1)).body.decompressed).toEqual(decompressed);
    fakeApi(() => json(200, apiDetail('POST / HTTP/1.1\r\n\r\n')));
    expect((await getRequest(1)).body.decompressed).toBeNull();
    for (const bad of [{ ratio: '4' }, { ratio: -1 }, { stages: [{ coding: 1, form: null, in: 0, out: 0 }] }, { reason: 1 }, { undone: null }]) {
      fakeApi(() => json(200, apiDetail('POST / HTTP/1.1\r\n\r\n', { body: { decompressed: { ...decompressed, ...bad } } })));
      expect((await failure(getRequest(1))).kind).toBe('invalid');
    }
  });

  it('reads findings with their decoded bytes, and refuses a finding of another shape', async () => {
    const detail = apiDetail('GET / HTTP/1.1\r\n\r\n', {
      findings: [
        { code: 'base64', variant: 'text', in: 'head', range: [4, 5], parent: null, decoded: btoa('<b>'), decoded_size: 3, truncated: false },
        { code: 'xss', in: 'decoded', range: [0, 3], parent: 0, decoded: null, decoded_size: 0, truncated: false },
        { code: 'analysis_failed', range: null, parent: null, decoded: null, decoded_size: 0, truncated: false },
      ],
      findingsDropped: 2,
    });
    fakeApi(() => json(200, detail));
    const c = await getRequest(4);
    expect(c.findingsDropped).toBe(2);
    expect(c.findings[0]).toMatchObject({ code: 'base64', variant: 'text', in: 'head', range: [4, 5], parent: null, decodedSize: 3 });
    expect(new TextDecoder().decode(c.findings[0]?.decoded ?? new Uint8Array())).toBe('<b>');
    expect(c.findings[1]).toMatchObject({ variant: '', in: 'decoded', parent: 0, decoded: null });
    expect(c.findings[2]).toMatchObject({ in: '', range: null });
    fakeApi(() => json(200, apiDetail('GET / HTTP/1.1\r\n\r\n', { findings: [{ code: 'xss', in: 'head', range: [0, 1], parent: '0', decoded: null, decoded_size: 0, truncated: false }] })));
    expect((await failure(getRequest(4))).kind).toBe('invalid');
    const without: Record<string, unknown> = apiDetail('GET / HTTP/1.1\r\n\r\n');
    delete without.findings;
    fakeApi(() => json(200, without));
    expect((await failure(getRequest(4))).kind).toBe('invalid');
  });

  it('asks for the first part of a body with a range and reads its size from the answer', async () => {
    const { calls } = fakeApi(() => bytesAnswer(206, new Uint8Array([1, 2, 3, 4]), { 'Content-Range': 'bytes 0-3/1000' }));
    const part = await getBody(5, 'received', 4);
    expect(calls[0]?.url).toBe('/api/requests/5/body');
    expect(calls[0]?.headers.range).toBe('bytes=0-3');
    expect(calls[0]?.credentials).toBe('same-origin');
    expect([...part.bytes]).toEqual([1, 2, 3, 4]);
    expect(part.total).toBe(1000);

    const d = fakeApi(() => bytesAnswer(200, new Uint8Array([9]), { 'Content-Length': '1' }));
    expect(await getBody(5, 'decoded', 4)).toEqual({ bytes: new Uint8Array([9]), total: 1 });
    expect(d.calls[0]?.url).toBe('/api/requests/5/body/decoded');
    const z = fakeApi(() => bytesAnswer(200, new Uint8Array([9])));
    await getBody(5, 'decompressed', 4);
    expect(z.calls[0]?.url).toBe('/api/requests/5/body/decompressed');
  });

  it('keeps no more than the preview when a server ignores the range', async () => {
    fakeApi(() => bytesAnswer(200, new Uint8Array(10000).fill(0x41), { 'Content-Length': '10000' }));
    const part = await getBody(5, 'received', 16);
    expect(part.bytes.length).toBe(16);
    expect(part.total).toBe(10000);
  });

  it('reads a range the server cannot satisfy for an empty body as an empty body', async () => {
    fakeApi(() => ({ ...json(416, { error: { code: 'range_not_satisfiable', message: 'the range is outside the bytes' } }), headers: { 'Content-Range': 'bytes */0' } }));
    expect(await getBody(5, 'decoded', 4)).toEqual({ bytes: new Uint8Array(), total: 0 });
    fakeApi(() => ({ ...json(416, { error: { code: 'range_not_satisfiable', message: 'the range is outside the bytes' } }), headers: { 'Content-Range': 'bytes */9' } }));
    expect((await failure(getBody(5, 'decoded', 4))).status).toBe(416);
  });

  it('refuses a part without its size, and turns an error of a download into a sentence', async () => {
    fakeApi(() => bytesAnswer(206, new Uint8Array([1])));
    expect((await failure(getBody(5, 'received', 4))).kind).toBe('invalid');
    fakeApi(() => json(409, { error: { code: 'conflict', message: 'the body is not chunked' } }));
    const e = await failure(getBody(5, 'decoded', 4));
    expect(e.message).toBe('The body is not chunked.');
    expect(e.status).toBe(409);
  });

  it('deletes one request, a list of requests and the requests of a group, and reads the count', async () => {
    const { calls } = fakeApi(() => json(200, { deleted_requests: 2, capture_updated: false }));
    expect(await deleteRequest(7)).toEqual({ value: 2, captureUpdated: false });
    expect((await deleteRequests([1, 2])).value).toBe(2);
    expect((await emptyGroup(5)).value).toBe(2);
    expect(calls.map((c) => `${c.method} ${c.url} ${c.body}`)).toEqual([
      'DELETE /api/requests/7 {}',
      'POST /api/requests/delete {"ids":[1,2]}',
      'DELETE /api/groups/5/requests {}',
    ]);
    expect(calls.every((c) => c.headers['content-type'] === 'application/json')).toBe(true);
  });

  it('refuses an empty list, more than the API takes and IDs that are no IDs, without a request', async () => {
    const { calls } = fakeApi(() => json(200, { deleted_requests: 0, capture_updated: true }));
    expect((await failure(deleteRequests([]))).kind).toBe('invalid');
    expect((await failure(deleteRequests(Array.from({ length: maxDeleteIDs + 1 }, (_, i) => i + 1)))).kind).toBe('invalid');
    expect((await failure(deleteRequests([1, 0]))).kind).toBe('invalid');
    expect((await failure(deleteRequests([1.5]))).kind).toBe('invalid');
    expect((await failure(deleteRequest(-1))).kind).toBe('invalid');
    expect((await failure(emptyGroup(0))).kind).toBe('invalid');
    await deleteRequests(Array.from({ length: maxDeleteIDs }, (_, i) => i + 1));
    expect(calls).toHaveLength(1);
  });
});
