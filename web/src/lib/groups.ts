// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import type { Drop, Group } from '../api/client';
import type { GroupState, GroupView } from '../model';

// A group that stopped at its limit stays "limit reached" until it is started
// again, as the capture role counts its requests as limit_reached.
export function groupState(g: Group): GroupState {
  if (g.running) return 'running';
  return g.lastStop === 'limit' ? 'limit' : 'stopped';
}

export function groupView(g: Group, drops: Drop[]): GroupView {
  return {
    id: g.id,
    pathPrefix: g.pathPrefix,
    host: g.host,
    state: groupState(g),
    // A stopped group shows its last window, so that a group that reached
    // its limit reads 25/25 rather than nothing.
    captured: (g.window ?? g.lastWindow)?.captured ?? null,
    limit: (g.window ?? g.lastWindow)?.limit ?? g.limit,
    windowStarted: g.window ? g.window.startedAt : null,
    stored: g.requests,
    notRecorded: drops.filter((d) => d.groupId === g.id).map((d) => ({ reason: d.reason, count: d.count })),
  };
}

// The name of a group in sentences: its prefix, and its host if it has one.
export function groupName(g: { pathPrefix: string; host: string }): string {
  const catchAll = g.pathPrefix === '/' && g.host === '' ? ' (catch-all)' : '';
  return `${g.pathPrefix}${g.host ? ` on ${g.host}` : ''}${catchAll}`;
}

// The rows of the list of requests that were not recorded: first the
// reasons without a group, then those of each group in the order of the
// groups. Counts of a group the list does not know (deleted a moment ago)
// keep their ID.
export function notRecordedRows(groups: Group[], drops: Drop[]) {
  const order = new Map(groups.map((g, i) => [g.id, i]));
  const names = new Map(groups.map((g) => [g.id, groupName(g)]));
  return [...drops]
    .sort((a, b) => (a.groupId === null ? -1 : (order.get(a.groupId) ?? groups.length)) - (b.groupId === null ? -1 : (order.get(b.groupId) ?? groups.length)))
    .map((d) => ({
      reason: d.reason,
      count: d.count,
      group: d.groupId === null ? undefined : (names.get(d.groupId) ?? `group ${d.groupId}`),
    }));
}
