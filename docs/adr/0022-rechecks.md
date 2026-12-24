# 0022. Payments that have ended are asked about again, for 30 days

Status: accepted, 2026-12-24

## Context

The provider reports each change up to six times within 31 seconds. If payments is stopped for longer, or a cut-over has died, all six get lost. For a payment that is open or being refunded this does no harm, because the worker asks the provider. About a payment that had ended nobody asked, and two things went unnoticed:

- The money of a captured payment went back at the provider. The order stayed `completed`, without its money.
- A payment that had failed was captured after all. The provider kept money for nothing.

This was a known limit until now. But reports get lost in normal operation, and `market audit` cannot see it, because it does not ask the provider.

## Decision

**The worker also asks about payments that are `captured` or `failed`.** The answer goes through `apply`, like every report. So a refund takes the courses back, and money for a failed attempt is returned.

**The intervals double.** The first question comes 2 minutes after the end (`MARKET_CHECK_PAYMENTS_AFTER`), which is long after the last report. The next ones come when the payment has been over for 4, 8 and 16 minutes, and so on. Most changes come soon, so they are found soon. A change is found at the latest when the payment is twice as old as it was then.

**The last question comes after 30 days.** A learner can ask for a refund for 14 days, so 30 days cover that time twice. That is 16 questions for a payment. The last one is repeated every 2 minutes until the provider has answered it. After that `next_check_at` is `NULL`.

**Open payments go first.** Before each question about an ended payment the worker looks for an open one or a refund. So a recheck delays those by one call at most, which ends after 5 seconds.

**One round asks at most 10 of these questions,** one after the other, and there is a pause of a second between rounds. This bounds the load for each process, also when a long queue has formed. When the provider does not answer one of them, the round ends.

**Every ended payment is asked about, also one without a charge.** "No such charge" can be true today and wrong in a minute, when the request to make it was stuck on its way. That was a second limit, and it is closed too.

**Existing rows need no backfill.** Their `next_check_at` is over, so each is asked about at least once after the migration. If a payment ended more than 30 days ago, that one answer is enough. The new time and `NULL` are ordinary values of a row. They move with a cut-over, count in its checksums, and the new place goes on where the old one was.

## Alternatives

- **Let the provider repeat its reports for days.** Real providers do that. But it is their decision, and a program that answers 204 and then loses the change would still not hear of it again.
- **Compare with a list of all changes of a day.** Fewer questions, and the better way with many payments. The fake provider has no such list, and the contract of a real one would decide how it looks.
- **Ask at fixed intervals.** Once per hour is late for the first minutes and 720 questions for each payment.
- **A column with the number of questions.** The time since the end says the same.

## Consequences

- Not found after the last question: a change more than 30 days after the end of a payment, when all of its reports get lost too. Nothing in the shop tells anybody then.
- Until the next question the shop and the provider disagree, and `market audit` does not say so. For a payment that ended 10 days ago that can be 10 days, if all reports got lost.
- A payment that is `refunded` is over for good. If the provider says `failed` about a captured payment, or does not know it any more, nothing happens.
- With 10 questions per second and process, the first pass over a million old payments takes more than a day.
- The migration builds an index, and payments cannot be written while it does.
- A process of the version before cannot read a payment whose `next_check_at` is `NULL`. The first one appears when a payment that is older than 30 days has been checked, so stop the old processes before the new ones start.
