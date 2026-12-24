# 0016. All tabs of a browser share one session

Status: accepted, 2026-12-24

## Context

A refresh token works once. A second use looks like a stolen copy, so the server ends the whole session. All tabs of a browser send the same cookie, and a page refreshes whenever it loads. Two tabs that refresh at the same moment would sign the learner out.

## Decision

`web/src/api/session.ts` holds the session. Three rules keep the refresh token safe:

1. In one tab, requests that got a 401 at the same time wait for the same refresh.
2. Between tabs, a refresh needs the lock `refresh` of the Web Locks API. The browser releases it when a tab is closed or crashes.
3. The tab that refreshed sends the new session to the others over a `BroadcastChannel`. A tab that had to wait for the lock takes that session. It refreshes itself only when none arrives within half a second.

Signing in and signing out are sent the same way, so no tab keeps showing somebody who left. When the user changes, everything private leaves the cache.

The access token stays in memory. An access token that is too old is replaced before a request, because public answers such as the recommendations do not refuse it. They would treat the learner as a guest.

## Alternatives

- The access token in `localStorage` would be shared without messages. Any script on the page could read it later, and the contract forbids it.
- A grace period on the server would accept a used token for some seconds. That changes the contract and gives a thief the same seconds.

## Consequences

- Web Locks need HTTPS or a local address. The `Secure` cookie needs the same.
- A page that is loaded again while its refresh is still running can lose the new cookie. The request has `keepalive`, so the browser finishes it, but the new page may send the old cookie before that. The learner then has to sign in again.
