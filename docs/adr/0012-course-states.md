# 0012. Withdrawing a course is final, and a price of 0 means no price

Status: accepted, 2026-12-23

## Context

The contract says that publishing "needs a price and one lesson", but `price_minor` is required and may be 0. It also gives `withdrawCourse` a 409 without naming a code, and does not say whether a withdrawn course can come back.

## Decision

- A price of 0 counts as missing. A payment provider cannot charge 0, so a free course would need its own way through the checkout.
- A withdrawn course stays withdrawn.
- Withdrawing a draft answers the new code `course_not_published`.
- Repeating `publish` or `withdraw` changes nothing and answers 200, so a retry is safe.

The rules are in `contracts/API_CONTRACT.md`. `contracts/openapi.yaml` did not change.

## Consequences

- There are no free courses.
- An instructor who withdraws by mistake has to create a new course.
