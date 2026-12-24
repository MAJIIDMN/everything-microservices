# 0015. The application serves the frontend from a directory

Status: accepted, 2026-12-24

## Context

The refresh cookie is `SameSite=Strict`, and the contract says that the API and the frontend share one origin. So one address has to answer both. In stage 3 a gateway stands in front of several services, and the build must not change for it.

## Decision

`internal/web` answers everything that is not a path of the API. The files come from the directory in `MARKET_WEB_DIR`. Without that setting the process serves the API alone.

- An unknown path gets `index.html`, because the frontend knows paths that the server does not. An unknown file under `/assets/` gets a 404, or a browser would run a page as a script.
- Files under `/assets/` have a hash in their name and are cached for a year. All others are checked each time.
- The policy is a header and starts at `default-src 'none'`. Scripts, styles, fonts, images and calls are allowed from the same origin only, and nothing inline. The script that sets the theme before the first paint is a file for this reason.

In the build all calls start with `/v1` on the address of the page. In stage 3 the gateway sends the routes of the extracted services away and everything else to the core, which keeps serving this directory.

## Alternatives

- Embedding the files with `go:embed` gives one binary, but every Go build and test would need a build of the frontend first.
- A web server such as nginx next to the application would add a process to stage 1 and a second place for the policy.
- A `<meta>` tag for the policy cannot forbid that other pages put this one in a frame.

## Consequences

- A deployment has two parts, the binary and the directory. The process refuses to start when the directory has no `index.html`.
- Images from other addresses do not load in course texts. The frontend leaves images out.
- `Strict-Transport-Security` is missing, because the application speaks plain HTTP. Whatever ends TLS in front of it has to send it.
