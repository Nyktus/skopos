<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { onBeforeUnmount, ref, useId } from 'vue';
import AppIcon from './AppIcon.vue';

// A question that has to be answered before anything else: the native modal
// dialog, which makes the rest of the page inert and closes on Escape. ask()
// opens it and resolves with the answer. The safe answer has the focus. After
// a "no", the focus returns to where it was; after a "yes", the caller moves
// it, because what had the focus may be gone.
defineProps<{ title: string; confirm: string; cancel?: string; danger?: boolean }>();

// A page can hold several questions; each is named by its own title.
const titleId = useId();
const dialog = ref<HTMLDialogElement | null>(null);
const keep = ref<HTMLButtonElement | null>(null);
let answer: ((yes: boolean) => void) | null = null;
let opener: HTMLElement | null = null;
let yes = false;

function ask(): Promise<boolean> {
  answer?.(false);
  opener = document.activeElement instanceof HTMLElement ? document.activeElement : null;
  yes = false;
  dialog.value?.showModal();
  keep.value?.focus();
  return new Promise((resolve) => {
    answer = resolve;
  });
}

function close(confirmed: boolean) {
  yes = confirmed;
  dialog.value?.close();
}

// Closing by a button, by Escape or by the page: the close event comes
// once in every case.
function onClose() {
  const confirmed = yes;
  yes = false;
  const done = answer;
  answer = null;
  if (!confirmed) opener?.focus();
  opener = null;
  done?.(confirmed);
}

onBeforeUnmount(() => {
  answer?.(false);
  answer = null;
});

defineExpose({ ask });
</script>

<template>
  <dialog
    ref="dialog"
    class="dialog"
    :aria-labelledby="titleId"
    @close="onClose"
  >
    <div class="dialog__body">
      <h2
        :id="titleId"
        class="dialog__title"
      >
        {{ title }}
      </h2>
      <slot />
      <div class="dialog__actions">
        <button
          type="button"
          class="button"
          :class="danger ? 'button--danger' : 'button--primary'"
          data-answer="yes"
          @click="close(true)"
        >
          <AppIcon
            v-if="danger"
            name="trash"
          />{{ confirm }}
        </button>
        <button
          ref="keep"
          type="button"
          class="button"
          data-answer="no"
          @click="close(false)"
        >
          {{ cancel ?? 'Cancel' }}
        </button>
      </div>
    </div>
  </dialog>
</template>
