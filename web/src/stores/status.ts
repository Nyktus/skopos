// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { computed, ref } from 'vue';
import type { Status } from '../api/client';
import type { CaptureStatus } from '../model';

// The answer of /api/status, which the shell asks for on every page: the
// header shows the storage figures, the groups page the counts of requests
// that were not recorded. null until the first answer.
export const status = ref<Status | null>(null);

// The pattern page sets its own figures, without an API.
export const sampleStatus = ref<CaptureStatus | null>(null);

export const captureStatus = computed<CaptureStatus | null>(() => {
  if (sampleStatus.value) return sampleStatus.value;
  const s = status.value?.storage;
  return s ? { stored: s.stored, pending: s.pending ?? 0, limit: s.limit } : null;
});
