# Example to-do app: implementation plan

Ten packages in three batches, run with nobody present. `SPEC.md` is the source of truth and `INTERFACES.md` is
the contract between packages. This plan is invented test data for wavego.

## Rules for every package

1. **Read first:** `SPEC.md` (§1, §2 and your part of §3), `INTERFACES.md` whole, and the sections of the
   packages you depend on.
2. **Nobody answers a question.** An open point has its default in `SPEC.md` §4: build to it, and name it under
   QUESTIONS FOR A PERSON in your report.
3. **Own only your files** (the file map below). A change you need in another package's file is an
   `integration:` note in your report.
4. **No new dependency** beyond the standard library and the SQLite driver 1.5 adds.
5. **Finish:** one commit, `todo1(<pkg>): <summary>`, a clean tree, the report.

## Check sets

**Go** (every package): `go build ./...`, `go test ./...`, `go vet ./...`.

**Page** (1.10, 2.1): the page's tests with `go test ./web/...`.

## Definition of done

The package's tests fail before and pass after; its check set passes; its "Done when" is shown by a named test;
one commit; the report is written.

## Batches and file map

| Batch | Packages | Why they can run together |
| --- | --- | --- |
| 1 | 0.1 | Alone: it adds the module and the store interface every other package uses |
| 2 | 1.1 to 1.7, 1.10 | Disjoint files: each package owns one folder |
| 3 | 2.1 | Alone: it owns the main and the routes |

| Package | Owns |
| --- | --- |
| 0.1 | `go.mod`, `todo/store.go`, `todo/model.go` |
| 1.1 | `todo/lists/` |
| 1.2 | `todo/items/` |
| 1.3 | `todo/due/` |
| 1.4 | `todo/search/` |
| 1.5 | `todo/sqlite/` |
| 1.6 | `todo/export/` |
| 1.7 | `todo/remind/` |
| 1.10 | `web/` |
| 2.1 | `cmd/todo/main.go`, `web/routes.go`, `e2e/` |

## Batch 1

### 0.1 Baseline: the module, the store interface, the failing tests

- **Reads:** `SPEC.md` whole; `INTERFACES.md` whole.
- **Depends on:** nothing.
- **Do:** the module; `List`, `Item` and the `Store` interface of `INTERFACES.md` §2; an in-memory store for the
  tests; one skipped test per package of batch 2, named in `PROGRESS.md`.
- **Check:** Go.
- **Done when:** `go test ./...` passes with the skipped tests listed.

## Batch 2

### 1.1 Lists: create, rename and delete a list

- **Reads:** `SPEC.md` §3.1; `INTERFACES.md` §2.
- **Depends on:** 0.1.
- **Do:** create, rename and delete a list; a list name is unique, trimmed, and at most 80 characters.
- **Check:** Go.
- **Done when:** a test creates two lists, refuses a third with a taken name, renames one and deletes the other.

### 1.2 Items: add, edit, tick and remove an item

- **Reads:** `SPEC.md` §3.2; `INTERFACES.md` §2.
- **Depends on:** 0.1.
- **Do:** add, edit, tick, untick and remove an item of a list; a ticked item keeps the time it was ticked.
- **Check:** Go.
- **Done when:** a test ticks an item, unticks it, and finds the tick time cleared.

### 1.3 Due dates: parse, store and sort by due date

- **Reads:** `SPEC.md` §3.3.
- **Depends on:** 0.1.
- **Do:** read "today", "tomorrow", a weekday or a date as a due date; sort a list's items by due date, items
  without one last.
- **Check:** Go.
- **Done when:** a table test covers each form and the sort order.

### 1.4 Search: find items by words in their text

- **Reads:** `SPEC.md` §3.4.
- **Depends on:** 0.1.
- **Do:** find the items whose text has every word of the query, in any case, across all lists.
- **Check:** Go.
- **Done when:** a test finds an item by two of its words in another order.

### 1.5 Storage: the SQLite store behind the interface

- **Reads:** `SPEC.md` §3.5; `INTERFACES.md` §2.
- **Depends on:** 0.1.
- **Do:** the `Store` interface on SQLite, the schema created on first open, the in-memory store's tests run
  against it too.
- **Check:** Go.
- **Done when:** the shared store tests pass on both stores.

### 1.6 Export: lists as Markdown and as JSON

- **Reads:** `SPEC.md` §3.6.
- **Depends on:** 0.1.
- **Do:** write a list as a Markdown checklist and as JSON; read the JSON back.
- **Check:** Go.
- **Done when:** a list survives a JSON round trip unchanged.

### 1.7 Reminders: a mail a day before an item is due

- **Reads:** `SPEC.md` §3.7.
- **Depends on:** 0.1, 1.3.
- **Do:** held until the open point of `SPEC.md` §4 on the mail server is answered.
- **Check:** Go.
- **Done when:** a test with a fake clock and a fake mailer sends one mail for an item due tomorrow.

### 1.10 Web page: one page that shows and edits the lists

- **Reads:** `SPEC.md` §3.8; `INTERFACES.md` §3.
- **Depends on:** 0.1.
- **Do:** one HTML page served from `web/`, with the lists on the left and the items of the chosen list on the
  right; forms post to the routes of `INTERFACES.md` §3.
- **Check:** Go and Page.
- **Done when:** a test renders the page for a store with two lists and finds both names.

## Batch 3

### 2.1 Wiring: the main, the routes, an end-to-end test

- **Reads:** `INTERFACES.md` whole; the reports of batch 2.
- **Depends on:** batch 2.
- **Do:** the main that opens the SQLite store and serves the page; the routes; one end-to-end test that adds a
  list and an item through the routes and finds them on the page.
- **Check:** Go and Page.
- **Done when:** the end-to-end test passes.
