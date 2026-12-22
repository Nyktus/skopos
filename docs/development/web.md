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
| `web/src/lib/` | Code without components: turning bytes into text and markers, sizes, times, hints for group settings, live updates, turning captured requests into what the views show |
| `web/src/stores/` | State that more than one view shows, such as the storage figures |
| `web/src/model.ts` | The shapes the components show |
| `web/src/styles/` | Fonts, design tokens, base styles and the layout of sheets, forms and dialogs |
| `web/src/testing/` | The stand-ins for the API and the event stream in tests, and the setup of the tests |
| `web/src/assets/fonts/` | The fonts as WOFF2 with their licences |
| `web/src/patterns/` | Synthetic sample data for the pattern page |
| `web/embed.go` | Embeds `web/dist`; `web/dist/.gitkeep` keeps the directory, so `go build` works without Node.js |
| `web/dist_test.go` | Checks the build for inline code and references to other hosts |

## Design

- The tokens in `web/src/styles/tokens.css` are the only source of colours, sizes and spacing. Light and dark are equal themes: every colour names both values with `light-dark()`, and `color-scheme` picks one. By default the page follows the operating system; a small switch in the header pins light or dark by setting `data-theme` on the root element. The choice is kept in `localStorage` under `skopos.theme`, the only thing the UI stores there: a setting of the browser, never data of Skopos. It is applied before the app mounts, so the page does not first show the other theme.
- Three type sizes; rank comes from weight, capitals and the reversed plate. The fonts are Atkinson Hyperlegible Next and Atkinson Hyperlegible Mono, drawn to keep easily confused characters apart (0 and O, 1, l and I). Both are under the SIL Open Font License 1.1; the licences lie beside the files.
- Proof marks carry the kind of a note in their shape, so that they read without colour.
- Each tag has a pair of colours, `--tag-<id>-ink` and `--tag-<id>-wash`, in light and dark. They colour tag switches and tag plaques and nothing else: never captured bytes, never a hover, never decoration. The name of a tag always stands beside its colour; `incomplete`, grey like `encoded`, also has a dashed frame. A tag the UI does not know, from a newer server, is grey and shows its ID; only IDs of the list in `web/src/lib/requests.ts` become part of a class name.
- In development builds, `/patterns` shows every component with synthetic data, including hostile values; `?section=requests`, `groups`, `link`, `marks`, `states` or `form` shows one section alone. The production build does not contain the page.

## Talking to the API

- One client in `web/src/api/client.ts` makes every request. Paths are relative and requests carry `credentials: 'same-origin'`, so the browser sends them to the origin of the page with the Basic credentials it already holds. The client never sets an `Authorization` header.
- Every change (`POST`, `PUT`, `DELETE`) is sent with `Content-Type: application/json`, an action without data with the body `{}`, because the server refuses anything else.
- Answers are read member by member into types; an answer of another shape, or one that is not JSON, is an error and never reaches a component half-read. Errors carry the message of the API, a fixed phrase that the client turns into a sentence; an internal error gets a sentence of the UI, because its phrase says nothing, and the server log has the cause. Answers without JSON, such as `401` and `403` in plain text from sign-in and the host check, get a sentence of the UI; their text is never shown.
- A change with `capture_updated: false` is a success: the UI says that capturing did not take it over and that the server log says why.
- Every request of a view is cancelled when the view goes, so that a late answer never lands in a view that is gone. Deleting captured requests is the exception: its calls carry no signal, because leaving the view must not stop a deletion half way, and the view ignores a late answer instead. A list of IDs to delete is refused by the client when it is empty or longer than 1,000.

## Updates

The server streams which kinds of data changed (see [api.md](api.md)); a view loads again through the API when a kind it shows changed. One stream serves the whole tab, for the header and the view together, and only while the tab is visible: a browser keeps at most six connections to a host over HTTP/1.1, so a stream per tab or per view would block every other request after a few tabs. When the tab shows again, the stream opens again, and every view loads at once, because what changed in between is unknown.

Without a stream, because the server refused it (too many streams, sign-in) or the connection broke, the views ask every five seconds, never two requests at a time, and the header says that updates are not live. The browser connects again by itself after a broken connection; after a refusal, the page tries again after a minute. The header shows `Live` while the stream is open.

The header loads `/api/status` on every page but the requests and groups pages, which load the status together with the groups, so that the counts belong to the groups. While a group is dragged, a change is on its way or a question is open, the groups page loads nothing, and a request already on its way is cancelled, so that nothing moves under the pointer and no answer from before a change lands after it. When the pause ends, the page loads at once.

## Requests

- The list of requests and the picked request share one page, `/` and `/requests/:id`; the filter of a group is the query `?group=`. A click on a request goes into the history, so that the back button returns to the request before; stepping with J and K replaces the entry. J on the last request loads older ones; so does the button at the end of the list.
- Each tile of the band filters the list and has a button in its corner to start or stop the group, which works as on the groups page. A stopped group shows the count of its last capture window, so a group that reached its limit reads 25/25. Deleting requests gives no room back in a window, so a group can read 25/25 and store 3; the empty list of a chosen group says its captured requests were deleted.
- The detail shows the percent-decoded path the request was matched by when it differs from the target, because escapes can hide characters such as a right-to-left override; a note beside the request line says so when they do.
- The list marks where the day changes, in UTC like the times. After waiting requests are taken in, the focus moves to the newest of them, and a screen reader hears arrivals and steps by ID, time and group, never by captured bytes. In the galley, C copies the focused line.
- New requests never move the list. A change counts the requests above the top of the list (`after`) and offers them behind a button; more than a page are offered as "100+", and taking them starts the list again at the top. An empty list shows new requests at once. A change of the groups reads everything the list holds again, in pages of at most 1,000 one after the other, so that requests that were deleted leave the list without new ones entering it; an answer from an older generation of the list is dropped. The detail checks on a change of the groups that its request still exists, with a list bounded on both sides that holds at most that request, and shows that it no longer does when it was deleted in another tab or with its group; it does not load the detail again, and a failed check changes nothing.
- Requests are deleted from the detail ("Delete request") or from a selection. Every slip has a checkbox beside its link, never inside it, labelled by ID and time only; Shift selects a range from the last one ticked, and X toggles the open request if the list shows it. While something is selected, a bar at the foot of the list offers "Select all N loaded", "Clear" and "Delete…"; it sits after the list, so that its appearing moves no slip, and it cannot delete more than 1,000 at a time. The selection is cleared when the filter changes and loses IDs that leave the list. A question names the number (for one request its ID and time), says that it cannot be undone, and fixes the IDs it counted: those are sent, whatever the list does while it is open. Afterwards the requests leave the list at once, the list starts a new generation so that an answer asked for before cannot bring them back, and it loads again, also after an error, because part of a large deletion may be gone. The focus goes to the next entry, else the one before, else the list; an open request that was deleted is replaced by the next entry, or by the list.
- The detail of a request is loaded once per ID, because a stored request never changes. Anomalies with a place in the head stand in the margin beside their line; the others, and the codes of a request Skopos could not read whole, stand above the views with their sizes and places in words. The anomaly `request_rejected` adds no note of its own, because the note of the code says why.
- The tags of the request stand under its request line, each a link to the list of every request with that tag, with the request still open.
- Findings of the analysis stand where anomalies stand: those in the head in the margin beside their line, those in the body above the views with the byte they start at. The words for each code are fixed sentences in `web/src/lib/requests.ts`; a variant only picks one, and an unknown code or variant gets a sentence that names no captured byte. A recognized pattern (an encoding, a hash, a token) has a mark of its own in turquoise ink; the marker of an attack or a scanner has another, in proof red. Findings of one kind on one line, or in the body, share one note that says how often, and every part they are about is underlined. Decoded bytes stand under their note as captured bytes, and a finding in them follows indented. The body view underlines what findings mark in the form it shows; the hex view gives those bytes a wash.
- The detail offers the exports beside the copy buttons: "Copy as curl", "Download HAR" and "Download raw". The command comes from the server; the page copies it only when every character in it is visible, by its own check (`plainText` in `web/src/lib/bytes.ts`), and never with escapes, because an escaped command would send other bytes. Below the buttons, a line per form says why there is none or what it leaves out, in fixed sentences from `web/src/lib/export.ts`; a command that reads its body from a file links the body download it names.
- The fact "Compression" says which codings were undone, the sizes and the ratio, and in a fixed sentence why a body was not decompressed or not to its end. It shows also when all went well, because the ratio matters by itself.
- Of the body, only the first 64 KiB are loaded, with a `Range` request, and the client stops reading there even when a server ignores the range. The view says how much more there is and links the download, whose file name the server gives. A chunked body can be shown decoded, and a body with content codings decompressed ("As received", "Decoded", "Decompressed"); both are marked as derived, and the bytes as received are the default. A derived form is loaded when it is picked, and an answer for a form picked before is dropped. Nothing is decompressed in the browser. Copying the body copies it as the view shows it, at most what the page holds, and the button and the message say which.

## Search and filters

- The form above the list collects a search term and the filters, and applying it writes them into the address under the names of the API, so that a link opens the same list. The group stays a tile of the band. The list, the count of new requests and loading older ones all carry the filter.
- The UI never searches captured bytes: the term goes to the server as typed, and the list shows what the server returned. The detail asks the server where the term occurs (`/matches`) and frames those places in the galley, the hex view and the body view, on a turquoise wash, apart from the underline of notes. A term the server refuses comes back as the error of the list, in the server's words.
- The bar above the list says what the filter keeps. A term or method from a link is shown through the byte text component, so that a link cannot hide characters in it.
- Under the search field, always in sight, every tag is a switch (`aria-pressed`) in the fixed order of the server. A click switches the tag on or off and applies the filter at once, with the search as the address holds it; a term typed but not applied stays in the field. Apply keeps the tags; Clear switches them off and empties every field, also one typed but not applied, and so does clearing the filter from the bar above the list. The tags stand in the address as `tag=injection,scanner`, in the order of the tags; unknown IDs in a link are left out. The search hint says that escapes are searched as sent.
- While a search or a filter by tag or code is active and requests wait for the analysis after writing, the UI says how many, because the server skips them until then.
- A slip carries the tags of the request as plaques, at most three, and "+N" for the rest, whose names are in its title and read by screen readers. Slips that wait for the analysis are read again with the next change, so that their tags appear without moving the list. Marks stay in the detail, the galley and the hex view.
- The IDs of the tags and the characters the analysis reports as hidden text come with test data that the server's tests write or read too (`web/src/lib/testdata/`), so that the two sides cannot drift apart.

## Group settings

- The form checks while typing, after the rules in [groups.md](groups.md), and shows hints. It never blocks saving: the server checks again, and when it refuses, its message is shown.
- A host with characters outside ASCII gets a suggestion in Punycode, worked out by the URL parser of the browser without network. It is taken over only on request, because the parser also lowers case and maps characters such as the full-width dot.
- The body of a response is edited as UTF-8 text only when a text field keeps its bytes. A textarea turns CRLF and a lone CR into LF, so a body with a carriage return, a NUL byte or invalid UTF-8 is kept byte for byte, shown in the hex view, and changed only when the analyst replaces it with text. A byte order mark is kept. Characters a reader cannot see in a field are named below it.
- Leaving the form with changes asks first, also when going straight to another group; reloading or closing the tab asks through the browser. The form is built anew for every path, so that it never shows the settings of another group.
- Each tile has an "Empty" button that deletes the requests of the group and keeps the group with its settings, place and capture windows. Its question names the number, says that it cannot be undone, that what was recorded still counts towards the limit of the window, and that requests on their way can still appear. The facts of a tile say "25 recorded in the window, 3 stored" ("last window" when stopped) when the window counted more than is stored.
- Groups are reordered by dragging, by the arrow keys on a handle, or by the buttons to move a group up and down, which need neither dragging nor a keyboard. Buttons that wait for a change in flight are marked with `aria-disabled` and do nothing, instead of being disabled, because a disabled button loses the keyboard focus.

## Connection and proxy

- The detail shows the connection as Skopos saw it and, apart from it, what a trusted proxy reported: the client, or why there is none, with the field it was read from, and the scheme and host. The client links to the list of every request from the same address (filter `client`); without a trusted proxy, the address of the connection does.
- Every forwarding field Skopos did not believe gets a note in the margin: all of them when the peer was no trusted proxy, the others when it was. Without a trusted proxy, the finding `forwarding_untrusted` of the analysis brings the same note, and the UI adds none of its own for a field whose finding is in the list; a finding that was cut for lack of room leaves the note of the UI, so that a flood of other findings cannot hide that a field is not believed. The list of fields is in `web/src/lib/requests.ts` and the same as that of the analysis, which a test checks; the configured field always counts as one.
- The values of a report are written by the server; the client refuses an address, a field name, a code or a host of another form, so that nothing of a request reaches the address bar through the filter link.

## Settings and the ClientHello

- The settings page saves a change as soon as it is made and sends every setting, because the server refuses a change that leaves one out. It shows the trusted proxies of each role in the process, which come from the environment and cannot be changed there. The checkbox shows what the server stored, not what was clicked, and goes back when the server refuses.
- The JA4 fingerprint in the detail links to the list of every request with the same fingerprint (filter `ja4`), with the request still open. The ClientHello below it lists the cipher suites, extensions and signature algorithms in the order the client sent them, with the names the server knows and GREASE values marked. A fingerprint and the names come from the server, never from captured bytes; the client refuses a fingerprint that is not of its form.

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
