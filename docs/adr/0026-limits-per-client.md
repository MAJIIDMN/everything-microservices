# 0026. One client cannot use up what all share

Status: accepted, 2026-12-25

## Context

An attack on a running stage 3 showed that every process had a limit, but the clients of it did not. Anybody may register as an instructor. The contract allowed courses of up to 32 MiB, and a page of own courses held 50 of them with all their text. Eight uploads at once, or one list of ten large courses, used up the 512 MB of the core. The kernel then ended it, and the shop was gone for everybody.

Three smaller limits were missing as well. A cart could hold so many courses that the event of its order was larger than the 1 MB that the broker accepts, so a paid order would never have been delivered. One address could try a common password on any number of accounts. A client that read its answer slowly could keep its connection for ever.

## Decision

- **A course has up to 8 MiB.** That is still 100 lessons of 50,000 letters. It is less for text with several bytes per character.
- **A page of own courses stops at 8 MiB of lesson text**, with at least one course. It can hold fewer items than `limit`, and `next_cursor` tells whether more follow. PostgreSQL adds up the sizes, so the core never loads what it does not send.
- **A gate in front of the requests that need much memory** (`httpapi.Gate`): 2 writes and 3 reads of own courses, and 6 reads of owned courses at once. The others wait, and answer 503 when their 10 seconds are over.
- **A cart holds up to 100 courses.** One more answers 409 `cart_full`.
- **100 wrong passwords per address in 15 minutes**, next to the 5 per account and address. Correct passwords do not count, because a school or an office shares one address. An IPv6 client counts with its /64.
- **An answer about mistakes names at most 500 of them**, and shortens long names of unknown fields. It leaves after the gate has let the next request in, and one body of 8 MiB with 850,000 unknown fields made an answer of 33 MB.
- **An answer has to be taken within a minute.** The server closes the connection then.
- **Ids of the provider have up to 255 characters.** PostgreSQL does not index much longer ones, and the webhook answered 500.

## Consequences

- With the same attack, the core stays below 230 MB of its 512 MB and never restarts.
- An upload keeps its place at the gate while its body arrives. Someone who sends slowly from two connections makes other instructors wait. A place per user would only ask the attacker for more accounts. Buying and learning have places of their own.
- A slow reader keeps its place too, for up to a minute. Someone who owns a course of 8 MiB and reads it from six connections makes other learners wait for their lessons. The other way, to give the place back before the answer has left, would bring the first attack back.
- Attackers with many addresses still get 100 guesses from each. A shop on the internet needs a check against leaked passwords, or a second factor.
- Stages 1 and 2 keep these gaps: their tags are never moved.

## Rejected

- **More memory for the core.** The attack needs a few more requests then, and the comparison of the stages has one budget for all (ADR 0025).
- **A list of own courses without the lessons.** It would be the better API, but the contract is approved and the frontend uses the lessons from the list.
- **A limit for requests per second at the gateway.** It counts requests, and one large request is enough for this attack.
