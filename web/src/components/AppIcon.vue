<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
// The icons of the UI, drawn for it on a 16-unit grid with one stroke width.
// They are decoration next to a text label and hidden from assistive
// technology; a button without visible text carries its own label.
export type IconName = 'play' | 'stop' | 'grip' | 'plus' | 'edit' | 'trash' | 'up' | 'down' | 'copy' | 'close' | 'back' | 'download';

defineProps<{ name: IconName }>();
</script>

<template>
  <svg
    class="icon"
    viewBox="0 0 16 16"
    width="16"
    height="16"
    fill="none"
    stroke="currentColor"
    stroke-width="1.5"
    stroke-linecap="square"
    aria-hidden="true"
    focusable="false"
  >
    <path
      v-if="name === 'play'"
      d="M4.5 2.75v10.5L13 8z"
      fill="currentColor"
      stroke-linejoin="miter"
    />
    <rect
      v-else-if="name === 'stop'"
      x="3.25"
      y="3.25"
      width="9.5"
      height="9.5"
      fill="currentColor"
    />
    <g
      v-else-if="name === 'grip'"
      fill="currentColor"
      stroke="none"
    >
      <rect
        x="4"
        y="2.5"
        width="2.5"
        height="2.5"
      />
      <rect
        x="9.5"
        y="2.5"
        width="2.5"
        height="2.5"
      />
      <rect
        x="4"
        y="6.75"
        width="2.5"
        height="2.5"
      />
      <rect
        x="9.5"
        y="6.75"
        width="2.5"
        height="2.5"
      />
      <rect
        x="4"
        y="11"
        width="2.5"
        height="2.5"
      />
      <rect
        x="9.5"
        y="11"
        width="2.5"
        height="2.5"
      />
    </g>
    <path
      v-else-if="name === 'plus'"
      d="M8 2.5v11M2.5 8h11"
    />
    <path
      v-else-if="name === 'edit'"
      d="M2.75 13.25h3L13 6 10 3 2.75 10.25zM8.5 4.5l3 3"
    />
    <path
      v-else-if="name === 'trash'"
      d="M2.5 4h11M6 4V2.5h4V4M4 4l.75 9.5h6.5L12 4M6.75 6.5v4.5M9.25 6.5v4.5"
    />
    <path
      v-else-if="name === 'up'"
      d="M8 13V3M3.5 7.5 8 3l4.5 4.5"
    />
    <path
      v-else-if="name === 'down'"
      d="M8 3v10M3.5 8.5 8 13l4.5-4.5"
    />
    <path
      v-else-if="name === 'close'"
      d="M3.5 3.5l9 9M12.5 3.5l-9 9"
    />
    <path
      v-else-if="name === 'back'"
      d="M13 8H3M7.5 3.5 3 8l4.5 4.5"
    />
    <path
      v-else-if="name === 'download'"
      d="M8 2.5v8M4.5 7 8 10.5 11.5 7M2.75 13.25h10.5"
    />
    <path
      v-else-if="name === 'copy'"
      d="M5.5 2.75H3.25v11h9.5v-11H10.5M5.5 1.75h5v2.5h-5zM5.75 7.5h4.5M5.75 10.25h4.5"
    />
  </svg>
</template>

<style scoped>
.icon {
  display: block;
  flex: none;
}
</style>
