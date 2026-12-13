// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { computed, defineComponent, h, type PropType } from 'vue';
import type { ByteMark } from '../model';
import ByteText from './ByteText';

// Captured bytes with the parts that findings are about underlined, as in
// the galley. Every piece is rendered by ByteText, so the bytes stay text
// and invisible characters stay visible; the marks only wrap them.
// Overlapping marks are joined, and a joined mark is an alarm if any part
// of it is.
export default defineComponent({
  name: 'MarkedBytes',
  props: {
    bytes: { type: Object as PropType<Uint8Array>, required: true },
    marks: { type: Array as PropType<ByteMark[]>, default: () => [] },
    maxChars: { type: Number, default: undefined },
  },
  setup(props) {
    const pieces = computed(() => {
      const joined: ByteMark[] = [];
      const sorted = props.marks
        .map((m) => ({ range: [Math.max(0, m.range[0]), Math.min(props.bytes.length, m.range[1])] as [number, number], alarm: m.alarm }))
        .filter((m) => m.range[0] < m.range[1])
        .sort((a, b) => a.range[0] - b.range[0]);
      for (const m of sorted) {
        const last = joined[joined.length - 1];
        if (last && m.range[0] < last.range[1]) {
          last.range = [last.range[0], Math.max(last.range[1], m.range[1])];
          last.alarm ||= m.alarm;
        } else {
          joined.push({ range: [...m.range], alarm: m.alarm });
        }
      }
      const out: { bytes: Uint8Array; mark: null | 'alarm' | 'note' }[] = [];
      let at = 0;
      for (const m of joined) {
        if (m.range[0] > at) out.push({ bytes: props.bytes.subarray(at, m.range[0]), mark: null });
        out.push({ bytes: props.bytes.subarray(m.range[0], m.range[1]), mark: m.alarm ? 'alarm' : 'note' });
        at = m.range[1];
      }
      if (at < props.bytes.length || out.length === 0) out.push({ bytes: props.bytes.subarray(at), mark: null });
      return out;
    });
    return () =>
      h(
        'span',
        { class: 'marked-bytes' },
        pieces.value.map((p) => {
          const text = h(ByteText, { bytes: p.bytes, maxChars: props.maxChars });
          return p.mark ? h('span', { class: ['byte-hit', { 'byte-hit--alarm': p.mark === 'alarm' }] }, [text]) : text;
        }),
      );
  },
});
