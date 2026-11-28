---
name: test-planning
description: Use when the request is about testing or QA, such as reviewing a test plan, suggesting test cases, finding which tests cover a module, triaging a failing or flaky test, judging release readiness, or writing a bug report.
integrations: [github]
---

# Test planning and QA

## Coverage and test review

- Find the tests next to the code they cover: `*_test.go`, `test_*.py`, `*.spec.ts`, `*.test.js`. Locate a named test file with search_files first, and read all the relevant test files together.
- Judge coverage by level: unit, integration and end-to-end. Say which behaviours and failure paths have no test, not only which files.
- When suggesting test cases, cover the happy path, the boundaries, invalid input, failure of each dependency, concurrency or ordering where it matters, and the regression that prompted the request.
- When reviewing a test plan, check that every requirement maps to a case, that each case has a verifiable expected result, and that the plan says what is out of scope and what gates the release.
- When changing a test file, follow the repository's existing test style and helpers.

## Triage of a failing test

- Work from the real output: name the failed suite and test case and quote the assertion error or the stack trace lines.
- Classify it: a genuine defect, a flaky test, an environment problem or a test configuration problem. Say what the classification rests on.
- For a flaky test, look for the cause (timing, shared state, ordering, an external dependency) and propose the fix rather than a retry.
- Close with the next step, and include the run URL when there is one.

## Bug reports and tickets

A bug report has a title that states the failure, the environment, exact reproduction steps, the expected and the actual result, and the evidence (log lines, a failing test, a run link). When asked to turn a test plan, a bug or a discussion into a ticket, create it with create_jira_ticket and fill it from the real content; list_jira_projects shows the project keys when none is given.

## Release readiness

Report it as evidence, not opinion: what was tested and at which level, what failed and why, what is untested, and the known risks that remain.
