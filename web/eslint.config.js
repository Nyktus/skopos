// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { defineConfig } from 'eslint/config';
import vue from 'eslint-plugin-vue';
import tseslint from 'typescript-eslint';

// Ways to turn text into markup or code. Captured data must never reach any
// of them, so the code of the UI uses none of them at all.
const markupSinks = ['innerHTML', 'outerHTML', 'srcdoc'];
// Vue binds a kebab-case attribute with .prop as the camel-case property, so
// the template rule matches both spellings.
const boundSinks = '/^(?:inner|outer)-?h-?t-?m-?l$|^srcdoc$/i';
const markupCalls = ['insertAdjacentHTML', 'setHTMLUnsafe', 'parseHTMLUnsafe', 'createContextualFragment'];
// write is a common name (streams, clipboard), so only the one of document
// is forbidden.
const documentCalls = ['write', 'writeln'];
const message = 'Captured data is shown as text only; see docs/development/secure-coding.md.';

// Selectors for the same sinks in places no-restricted-properties does not
// see: a key of an object, which Vue sets as a DOM property when the object
// goes to v-bind or to a render function, also written as a string, and
// member access inside a template.
const names = (list) => `/^(?:${list.join('|')})$/`;
const sinkSyntax = [
  `Property[key.name=${names(markupSinks)}]`,
  `Property[key.value=${names(markupSinks)}]`,
].map((selector) => ({ selector, message }));
const templateSyntax = [
  ...sinkSyntax,
  ...[`MemberExpression[property.name=${names([...markupSinks, ...markupCalls, ...documentCalls])}]`,
    `MemberExpression[property.value=${names([...markupSinks, ...markupCalls, ...documentCalls])}]`,
  ].map((selector) => ({ selector, message })),
];

export default defineConfig(
  { ignores: ['dist/', 'node_modules/'] },
  tseslint.configs.strict,
  vue.configs['flat/recommended'],
  {
    files: ['**/*.vue'],
    languageOptions: { parserOptions: { parser: tseslint.parser } },
  },
  {
    // no-implied-eval only follows globals it knows; these are the browser's
    // ways to run a string, declared here without a package of all globals.
    languageOptions: {
      globals: {
        window: 'readonly',
        self: 'readonly',
        setTimeout: 'readonly',
        setInterval: 'readonly',
        execScript: 'readonly',
      },
    },
    rules: {
      'vue/no-v-html': 'error',
      'vue/no-v-text-v-html-on-component': 'error',
      'vue/no-restricted-v-bind': ['error', { argument: boundSinks, message }],
      'no-eval': 'error',
      'no-implied-eval': 'error',
      'no-new-func': 'error',
      'no-restricted-properties': [
        'error',
        ...[...markupSinks, ...markupCalls].map((property) => ({ property, message })),
        ...documentCalls.map((property) => ({ object: 'document', property, message })),
      ],
      'no-restricted-syntax': ['error', ...sinkSyntax],
      'vue/no-restricted-syntax': ['error', ...templateSyntax],
    },
  },
);
