// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { computed, defineComponent, h, type PropType } from 'vue';
import type { ByteMark } from '../model';
import { pieces } from '../lib/marks';
import ByteText from './ByteText';

// Captured bytes with the parts that findings are about underlined, as in
// the galley, and the places a search term matched framed. Every piece is
// rendered by ByteText, so the bytes stay text and invisible characters stay
// visible; the marks only wrap them. Overlapping marks are joined, and a
// joined mark is an alarm if any part of it is.
export default defineComponent({
  name: 'MarkedBytes',
  props: {
    bytes: { type: Object as PropType<Uint8Array>, required: true },
    marks: { type: Array as PropType<ByteMark[]>, default: () => [] },
    matches: { type: Array as PropType<[number, number][]>, default: () => [] },
    maxChars: { type: Number, default: undefined },
  },
  setup(props) {
    const parts = computed(() => pieces(0, props.bytes.length, props.marks, props.matches));
    return () =>
      h(
        'span',
        { class: 'marked-bytes' },
        parts.value.map((p) => {
          let node = h(ByteText, { bytes: props.bytes.subarray(p.from, p.to), maxChars: props.maxChars });
          if (p.mark) node = h('span', { class: ['byte-hit', { 'byte-hit--alarm': p.mark === 'alarm' }] }, [node]);
          if (p.match) node = h('mark', { class: 'byte-match' }, [node]);
          return node;
        }),
      );
  },
});
