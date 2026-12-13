// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { readGroup, type Drop } from '../api/client';
import { apiGroup } from '../testing/api';
import { groupName, groupView, notRecordedRows } from './groups';

const stopped = { running: false, window: null };

describe('groups for display', () => {
  it('tells running, stopped and stopped at the limit apart', () => {
    expect(groupView(readGroup(apiGroup()), []).state).toBe('running');
    expect(groupView(readGroup(apiGroup({ ...stopped, last_stop: 'manual' })), []).state).toBe('stopped');
    expect(groupView(readGroup(apiGroup({ ...stopped, last_stop: null })), []).state).toBe('stopped');
    expect(groupView(readGroup(apiGroup({ ...stopped, last_stop: 'limit' })), []).state).toBe('limit');
  });

  it('counts the last window of a stopped group, so that a group at its limit reads 25/25', () => {
    const lastWindow = { id: 7, started_at: '2026-12-12T13:58:02.114207Z', stopped_at: '2026-12-12T14:00:00.000000Z', stop_reason: 'limit', limit: 25, captured: 25 };
    const full = groupView(readGroup(apiGroup({ ...stopped, last_stop: 'limit', last_window: lastWindow, limit: 40 })), []);
    expect([full.state, full.captured, full.limit, full.windowStarted]).toEqual(['limit', 25, 25, null]);
  });

  it('counts the open window and nothing for a group that never ran', () => {
    const run = groupView(readGroup(apiGroup()), []);
    expect([run.captured, run.limit, run.windowStarted]).toEqual([3, 25, '2026-12-12T13:58:02.114207Z']);
    const stop = groupView(readGroup(apiGroup({ ...stopped, limit: 40 })), []);
    expect([stop.captured, stop.limit, stop.windowStarted]).toEqual([null, 40, null]);
  });

  it('takes the counts of its own group only', () => {
    const drops: Drop[] = [
      { reason: 'group_stopped', groupId: 1, count: 4, lastAt: '' },
      { reason: 'group_stopped', groupId: 2, count: 9, lastAt: '' },
      { reason: 'no_group', groupId: null, count: 1, lastAt: '' },
    ];
    expect(groupView(readGroup(apiGroup()), drops).notRecorded).toEqual([{ reason: 'group_stopped', count: 4 }]);
  });

  it('lists counts without a group first, then by the order of the groups', () => {
    const groups = [readGroup(apiGroup({ id: 2, path_prefix: '/b' })), readGroup(apiGroup({ id: 1, path_prefix: '/', host: '' }))];
    const drops: Drop[] = [
      { reason: 'limit_reached', groupId: 1, count: 1, lastAt: '' },
      { reason: 'store_error', groupId: 9, count: 2, lastAt: '' },
      { reason: 'group_stopped', groupId: 2, count: 3, lastAt: '' },
      { reason: 'malformed', groupId: null, count: 4, lastAt: '' },
    ];
    expect(notRecordedRows(groups, drops)).toEqual([
      { reason: 'malformed', count: 4, group: undefined },
      { reason: 'group_stopped', count: 3, group: '/b' },
      { reason: 'limit_reached', count: 1, group: '/ (catch-all)' },
      { reason: 'store_error', count: 2, group: 'group 9' },
    ]);
  });

  it('names a group by prefix and host', () => {
    expect(groupName({ pathPrefix: '/a', host: 'x.net' })).toBe('/a on x.net');
    expect(groupName({ pathPrefix: '/', host: 'x.net' })).toBe('/ on x.net');
    expect(groupName({ pathPrefix: '/', host: '' })).toBe('/ (catch-all)');
  });
});
