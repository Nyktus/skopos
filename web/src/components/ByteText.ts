// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { computed, defineComponent, h, type PropType } from 'vue';
import { segments, size } from '../lib/bytes';

// Captured bytes as text. Every value becomes a text node; invisible
// characters and invalid bytes appear as markers, and a long value ends in a
// cut that says how much it hides. A render function rather than a template,
// because the element keeps white space as it is and a template would add
// its own. The styles are in styles/bytes.css.
export default defineComponent({
  name: 'ByteText',
  props: {
    bytes: { type: [Object, null] as PropType<Uint8Array | null>, required: true },
    maxChars: { type: Number, default: undefined },
  },
  setup(props) {
    const parts = computed(() => (props.bytes ? segments(props.bytes, { maxChars: props.maxChars }) : []));
    return () => {
      if (props.bytes === null) return h('span', { class: 'bytes-unread' }, 'not read');
      return h(
        'span',
        { class: 'bytes' },
        parts.value.map((part) => {
          if (part.kind === 'text') return part.text;
          if (part.kind === 'mark') return h('span', { class: ['bytes__mark', `bytes__mark--${part.tone}`], title: part.name }, part.label);
          return h('span', { class: 'bytes__cut', title: `${part.hidden} more bytes, cut for display` }, `${size(part.hidden)} more`);
        }),
      );
    };
  },
});
