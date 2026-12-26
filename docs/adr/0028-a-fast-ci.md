# 0028. CI compiles things once and tests everything every time

Status: accepted, 2026-12-25. Changed on 2026-12-26: a push no longer starts the workflow, because the project has no more minutes on GitHub. The same `make` targets run on the computer of the developer before a push, see [the README](../../README.md#ci). The workflow can be started by hand, and what is below holds for such a run.

## Context

A job in CI may take 8 minutes. The slowest one needed up to 7 minutes and 27 seconds, so the next long test would have broken the limit. Most of that was no testing. A runner has 2 cores, and each job compiled the same packages from nothing: about a minute for the tests with the race detector, another one for `market`, and 80 seconds for the images of stage 3. In `test-stage3` the first test began after four minutes.

## Decision

**The tests share a cache of compiled dependencies.** `test-pg` compiles every test, so it alone writes the cache, once for each `go.sum` and version of Go. The other jobs only read it. The first job keeps its own cache, because that one also holds the linters and takes half a minute to unpack.

**One job builds the images of stage 3.** `make images` builds them with the same Dockerfile and Compose file as before, and four jobs load them. The key is a hash of everything that goes into them, from the names and contents that Git has. The function `hashFiles` of GitHub leaves the names out, so a renamed migration would get the images of before. When nothing of that has changed, the images of an earlier run are the same, and nobody builds them.

**The tests of a running stage 3 are in three groups.** `test-cores` and `test-failures` name their tests, and `test-stage3` runs all others. A new test that nobody puts into a group runs there, so none can be forgotten.

**A run tests everything.** It does not look at which files have changed. A list of what a change can break would have to be right every time, and nobody would notice when it is not.

## What a cache may not do

A cache may save work, and it may not decide whether a test passes. Go finds compiled packages by the content of their sources, so an old cache costs time and nothing else. All suites run with `-count=1`, which never takes the result of an earlier run. Go would keep a result while the files that it saw are the same, and it does not see what a test lets `docker` or `go list` read.

A target that names its tests would be green and empty after one of them gets another name. A test compares the names in the Makefile with the tests in the package of that target.

## Alternatives

- **More tests at the same time in one process.** With 8 instead of 2 on two cores, `internal/app` took 283 seconds instead of 290, and two tests failed. The suite waits for the processor, and not for time.
- **Splitting `internal/app` over two jobs.** After its last test the suite looks whether every operation of the contract and every event was checked. That only works when all tests ran in one process, so half a suite would lose both checks without a word.
- **Fewer random runs, or a slow workflow for the long tests.** That is faster because it tests less.
- **Sharing compiled test programs.** It saves some more seconds of linking, but CI would then run other commands than a developer does.

## Consequences

- The jobs with a stage 3 wait for the images. A whole run is therefore longer than its slowest job.
- The first run after a change of `go.sum` or of the Go version compiles everything again and is slower.
- GitHub deletes caches that nobody has used for a week. Then the same happens.
