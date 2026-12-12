// @vitest-environment node
// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { ESLint } from 'eslint';
import { describe, expect, it } from 'vitest';

// The linter is the guard that keeps markup sinks out of the UI. These cases
// make sure each rule catches what it is for, so that a change to the
// configuration that disables one fails here instead of going unnoticed.
const eslint = new ESLint();

async function ruleIDs(code: string, filePath: string) {
  const [result] = await eslint.lintText(code, { filePath });
  // Only errors count: a warning would let the build pass.
  return (result?.messages ?? []).filter((m) => m.severity === 2).map((m) => m.ruleId);
}

const vue = (template: string) => `<template>${template}</template>\n`;

describe('lint rules against markup sinks', () => {
  it.each([
    [vue('<div v-html="raw"></div>'), 'vue/no-v-html'],
    [vue('<div :innerHTML="raw"></div>'), 'vue/no-restricted-v-bind'],
    [vue('<div v-bind:inner-h-t-m-l.prop="raw"></div>'), 'vue/no-restricted-v-bind'],
    [vue('<div :outer-html="raw"></div>'), 'vue/no-restricted-v-bind'],
    [vue('<iframe :srcdoc="raw"></iframe>'), 'vue/no-restricted-v-bind'],
    [vue('<div v-bind="{ innerHTML: raw }"></div>'), 'vue/no-restricted-syntax'],
    [vue(`<div v-bind="{ 'outerHTML': raw }"></div>`), 'vue/no-restricted-syntax'],
    [vue('<button @click="$el.innerHTML = raw"></button>'), 'vue/no-restricted-syntax'],
    [vue(`<button @click="$el['insertAdjacentHTML']('afterend', raw)"></button>`), 'vue/no-restricted-syntax'],
  ])('finds %s', async (code, rule) => {
    expect(await ruleIDs(code, 'src/ProbeView.vue')).toContain(rule);
  });

  it.each([
    ['el.innerHTML = raw;', 'no-restricted-properties'],
    ['el.outerHTML = raw;', 'no-restricted-properties'],
    ["el.insertAdjacentHTML('beforeend', raw);", 'no-restricted-properties'],
    ['el.setHTMLUnsafe(raw);', 'no-restricted-properties'],
    ['document.createRange().createContextualFragment(raw);', 'no-restricted-properties'],
    ['document.write(raw);', 'no-restricted-properties'],
    ["h('div', { innerHTML: raw });", 'no-restricted-syntax'],
    ["h('div', { 'srcdoc': raw });", 'no-restricted-syntax'],
    ["el['innerHTML'] = raw;", 'no-restricted-properties'],
    ['document.writeln(raw);', 'no-restricted-properties'],
    ['eval(raw);', 'no-eval'],
    ['new Function(raw);', 'no-new-func'],
    ["setTimeout('run()', 1);", 'no-implied-eval'],
    ["window.setInterval('run()', 1);", 'no-implied-eval'],
  ])('finds %s', async (code, rule) => {
    expect(await ruleIDs(`declare const el: HTMLElement, raw: string, h: Function;\n${code}\n`, 'src/probe.ts')).toContain(rule);
  });

  // The rules must not get in the way of code that has nothing to do with
  // markup, or someone will switch them off.
  it.each([
    ['declare const w: WritableStreamDefaultWriter;\nvoid w.write(new Uint8Array());\n'],
    ["void navigator.clipboard.writeText('x');\n"],
    ["const o = { inner: 1, html: 'x' };\nvoid o;\n"],
  ])('accepts %s', async (code) => {
    expect(await ruleIDs(code, 'src/probe.ts')).toEqual([]);
  });

  it('accepts text interpolation', async () => {
    expect(await ruleIDs(vue('<pre>{{ raw }}</pre>'), 'src/ProbeView.vue')).toEqual([]);
  });
});
