# 0017. The end-to-end tests know two addresses

Status: accepted, 2026-12-24

## Context

The same journeys have to judge three stages with different processes, databases and brokers. Some of them wait for things that take minutes in production: an order expires after 30 minutes, and a lost confirmation is noticed after 2.

## Decision

The suite in `tests/e2e/` runs with Playwright. It knows `BASE_URL` and `PROVIDER_URL`, the address of the fake payment provider, where it checks what was really charged. It never looks into a database, a log or a process.

- Every test makes its own users and courses with random names. So tests run side by side, and the suite can run again on the same data.
- `scripts/stage3.sh` starts stage 3 with random secrets and runs a command against it. Each stage has a script of its own, those of the stages before are at their tags, and the suite stays as it is.
- A stage under test needs shorter times: `MARKET_TIME_TO_PAY` of 60 seconds or less, `MARKET_CHECK_PAYMENTS_AFTER` of about 10 seconds, and a high `MARKET_REGISTRATIONS_PER_ADDRESS`. The script sets them. J5 reads the time to pay from the order and fails with an explanation when it is too long.
- Journeys that a learner makes go through the pages, those of an instructor through the API. The API also prepares what a test is not about.
- Every test fails on an error in the browser console. axe checks every screen in both themes at 360 and 1280 px.
- Nothing is tried twice. A test that fails sometimes is a bug.

| Package | Why it is needed |
|---|---|
| `@playwright/test` | Real tabs, cookies and locks. The session cannot be tested without them |
| `@axe-core/playwright` | Finds missing labels, bad contrast and a wrong order of headings |

## Alternatives

- Go tests with a browser driver would keep one language. The types of the contract, the locators and the traces of Playwright would have to be rebuilt.
- A clock that the tests can move would be faster than waiting. The application would need a door for it, and a door in production code is a risk.

## Consequences

- The suite waits about 40 seconds for the expiry of an order. Other tests run in that time.
- Only Chromium is tested.
- `make e2e` downloads a browser the first time.
