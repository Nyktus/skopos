# Web UI

The web UI is a Vue 3 single-page application in TypeScript, built with Vite. It lives in `web/`, a Node.js project of its own, and its build in `web/dist` is embedded into the server binary by package `web`. The rules for showing captured data are in [secure-coding.md](secure-coding.md); this page covers how the UI is built and served.

## Layout

| Path | Content |
|---|---|
| `web/src/main.ts` | Entry point: creates the app and the router |
| `web/src/router.ts` | Routes; the address bar holds the path, so links to a captured request work |
| `web/src/App.vue` | Shell: header with the navigation and the storage figures |
| `web/src/views/` | One component per route |
| `web/src/components/` | Components of the views; `ByteText.ts` is the one way captured bytes reach the page |
| `web/src/api/` | The client of the API: requests, errors, and reading answers into types |
| `web/src/lib/` | Code without components: turning bytes into text and markers, sizes, times, hints for group settings, polling |
| `web/src/stores/` | State that more than one view shows, such as the storage figures |
| `web/src/model.ts` | The shapes the components show |
| `web/src/styles/` | Fonts, design tokens, base styles and the layout of sheets, forms and dialogs |
| `web/src/testing/` | The stand-in for the API in tests and the setup of the tests |
| `web/src/assets/fonts/` | The fonts as WOFF2 with their licences |
| `web/src/patterns/` | Synthetic sample data for the pattern page |
| `web/embed.go` | Embeds `web/dist`; `web/dist/.gitkeep` keeps the directory, so `go build` works without Node.js |
| `web/dist_test.go` | Checks the build for inline code and references to other hosts |

## Design

- The tokens in `web/src/styles/tokens.css` are the only source of colours, sizes and spacing. Light and dark are equal themes, chosen by the operating system with `prefers-color-scheme`; there is no switch, because it would have to be stored.
- Three type sizes; rank comes from weight, capitals and the reversed plate. The fonts are Atkinson Hyperlegible Next and Atkinson Hyperlegible Mono, drawn to keep easily confused characters apart (0 and O, 1, l and I). Both are under the SIL Open Font License 1.1; the licences lie beside the files.
- Proof marks carry the kind of a note in their shape, so that they read without colour.
- In development builds, `/patterns` shows every component with synthetic data, including hostile values; `?section=requests`, `groups`, `link`, `marks`, `states` or `form` shows one section alone. The production build does not contain the page.

## Talking to the API

- One client in `web/src/api/client.ts` makes every request. Paths are relative and requests carry `credentials: 'same-origin'`, so the browser sends them to the origin of the page with the Basic credentials it already holds. The client never sets an `Authorization` header.
- Every change (`POST`, `PUT`, `DELETE`) is sent with `Content-Type: application/json`, an action without data with the body `{}`, because the server refuses anything else.
- Answers are read member by member into types; an answer of another shape, or one that is not JSON, is an error and never reaches a component half-read. Errors carry the message of the API, a fixed phrase that the client turns into a sentence; an internal error gets a sentence of the UI, because its phrase says nothing, and the server log has the cause. Answers without JSON, such as `401` and `403` in plain text from sign-in and the host check, get a sentence of the UI; their text is never shown.
- A change with `capture_updated: false` is a success: the UI says that capturing did not take it over and that the server log says why.
- Every request of a view is cancelled when the view goes, so that a late answer never lands in a view that is gone.

## Updates

Until the server sends events, the views ask again every five seconds, only while the tab is visible and never two requests at a time; when the tab shows again, they ask at once. The header asks for `/api/status` on every page but the groups page, which asks for the groups and the status together, so that the counts belong to the groups. While a group is dragged, a change is on its way or a question is open, the groups page asks nothing, and a request already on its way is cancelled, so that nothing moves under the pointer and no answer from before a change lands after it. When the pause ends, the page asks at once.

## Group settings

- The form checks while typing, after the rules in [groups.md](groups.md), and shows hints. It never blocks saving: the server checks again, and when it refuses, its message is shown.
- A host with characters outside ASCII gets a suggestion in Punycode, worked out by the URL parser of the browser without network. It is taken over only on request, because the parser also lowers case and maps characters such as the full-width dot.
- The body of a response is edited as UTF-8 text only when a text field keeps its bytes. A textarea turns CRLF and a lone CR into LF, so a body with a carriage return, a NUL byte or invalid UTF-8 is kept byte for byte, shown in the hex view, and changed only when the analyst replaces it with text. A byte order mark is kept. Characters a reader cannot see in a field are named below it.
- Leaving the form with changes asks first, also when going straight to another group; reloading or closing the tab asks through the browser. The form is built anew for every path, so that it never shows the settings of another group.
- Groups are reordered by dragging, by the arrow keys on a handle, or by the buttons to move a group up and down, which need neither dragging nor a keyboard. Buttons that wait for a change in flight are marked with `aria-disabled` and do nothing, instead of being disabled, because a disabled button loses the keyboard focus.

## Commands

| Command | Purpose |
|---|---|
| `make web-build` | Build the UI into `web/dist` |
| `make web-lint` | ESLint and type checks with `vue-tsc` |
| `make web-test` | Component and lint-rule tests with Vitest |
| `make web-audit` | `npm audit`: findings in packages of the build fail, findings in packages of the tools are reported |
| `make build` | Build the UI, then the binary into `bin/` |

`make check` builds the UI first and runs `web-lint`, `web-test` and `web-audit` besides the Go checks. Tests never reach a network: `fetch` fails in every test that does not replace it with the stand-in in `web/src/testing/api.ts`. The tests in `web/dist_test.go` skip without a build, so that `go test` works without Node.js; `make check` sets `SKOPOS_REQUIRE_WEB_BUILD`, which makes them fail instead.

For development, `npm run dev` in `web/` starts the Vite server, which forwards `/api` to a Skopos UI listener on `127.0.0.1:9090`. The development server does not send the content security policy; only the build served by Skopos does.

## Packages

- Every version in `package.json` is exact, and `package-lock.json` is committed. `web/.npmrc` disables install scripts and accepts only releases that are at least seven days old (`min-release-age=7`).
- Never run `npx`. Tools run through the scripts in `package.json`, which use the installed versions.
- A new package needs the approval of a maintainer, with the reason the existing ones are not enough.
- npm packages may contain Go code. `go.mod` ignores `web/node_modules`, so that `./...` never matches it.

## Serving

Package `internal/ui` serves the build on the UI listener, after the same checks as the API (security headers, `Host`, cross-origin, sign-in):

- `GET` and `HEAD` on a path without a file extension answer `index.html`, and the router of the page decides what to show. Other methods get `405`.
- A file of the build is served with a content type from a fixed table, never sniffed. Files under `assets/` carry a hash in their name and may be cached for a year, as `private`, because they are served after sign-in. Everything else is `no-store`.
- `404` for: paths under `/api` that the API does not answer, paths with an extension that name no file, `/index.html` by name, and any path with a segment that starts with a dot (hidden files and dot segments, also escaped as `%2e`).
- A binary built without the UI answers `404` on every page.

## Guards in the build

- The page holds no inline script, style or event handler, so the content security policy needs neither `'unsafe-inline'` nor `'unsafe-eval'`. Vite writes scripts and styles into files; the module preload polyfill, which would add code to the page, is off, and nothing is inlined as a `data:` URL.
- The runtime of Vue is used without its template compiler, so the UI builds no code from text.
- ESLint fails on every way to turn text into markup or code: `v-html`; `innerHTML`, `outerHTML` and `srcdoc` as a binding (also as `.prop` in kebab case), as a key of an object (which Vue sets as a DOM property when the object goes to `v-bind` or to a render function, also as a string key) and as a member, in scripts and in templates; `insertAdjacentHTML`, `setHTMLUnsafe`, `parseHTMLUnsafe`, `createContextualFragment`, `document.write`, `eval`, `new Function` and strings passed to `setTimeout` or `setInterval`. `web/src/lint.test.ts` checks that each rule still reports an error, and that code without markup, such as the `write` of a stream, passes.
