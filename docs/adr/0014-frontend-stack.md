# 0014. A static React build with few packages

Status: accepted, 2026-12-24

## Context

One frontend has to work with all three stages. It must not know which one answers, and its types have to follow the contract. The design fixes React, TypeScript, Vite, TanStack Query and `openapi-typescript`.

## Decision

The frontend in `web/` is a set of static files. All server data is in TanStack Query. The access token is the only other shared state, in one small module.

| Package | Why it is needed |
|---|---|
| `react`, `react-dom`, `@tanstack/react-query` | Fixed by the design |
| `react-router` | Addresses, return paths and the scroll position. The browser alone offers none of them for a single page |
| `openapi-fetch` | Calls that are checked against the generated types. Without it each call would name its types by hand |
| `react-markdown` | Course text. It builds React elements and never sets HTML, so markup in a text stays text |
| `@fontsource-variable/*` | Atkinson Hyperlegible Next was drawn for readers with low vision, Literata for long texts on screens. Served from our own address, so no visitor is reported to a font service |

Development only: `vite`, `vitest`, `jsdom`, Testing Library, `msw` (answers for tests, checked against the generated types), `biome` (formatter and linter in one), `typescript`, `openapi-typescript`.

TypeScript stays at 5.9, because `openapi-typescript` needs the compiler interface of version 5.

`web/` and `tests/e2e/` are two packages of one pnpm workspace with one lockfile. All versions are exact.

`src/api/schema.d.ts` is generated and committed. `make lint` fails when it does not fit the contract, and `make web` fails when a visit loads too much compressed JavaScript: more than 130 KB when it starts on the first page, 165 KB on the largest one, or 200 KB for all pages together.

Each page is a file of its own (since 2026-12-25). The first visit loads the frame of the shop and one page, without the part that shows course text. The others follow in the background once the first page is there. So a click needs no request, and the shop still opens pages when the network is gone or a new version has replaced the files.

## Consequences

- Styles are one plain CSS file with custom properties. There is no component library to learn or to update.
- A change of the contract shows up as a type error in every screen it touches.
- Without JavaScript the page is empty. Search engines are not a goal here.
