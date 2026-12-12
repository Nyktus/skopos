// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { ref } from 'vue';
import type { CaptureStatus } from '../model';

// The storage figures the header shows. Nothing sets them before the API is
// wired up; the header then shows none.
export const captureStatus = ref<CaptureStatus | null>(null);
