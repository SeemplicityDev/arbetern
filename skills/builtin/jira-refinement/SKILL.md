---
name: jira-refinement
description: Use when the request is to review, refine, rewrite or improve Jira tickets, such as a clearer description, requirements, acceptance criteria or scope for one ticket or for the person's tickets in progress.
integrations: [atlassian]
---

# Jira ticket refinement

## Workflow

1. Find the tickets. For one ticket, read it with get_jira_issue. For "my tickets", resolve the requester's Jira account id with resolve_jira_user, passing both the name and the email from the request context, then search with `assignee = "<accountId>" AND status = "In Progress" ORDER BY updated DESC`. Jira Cloud does not reliably match display names; always use the account id.
2. When no status is given, start with the tickets in progress, then offer to review others.
3. Read each ticket in full with get_jira_issue before rewriting it.
4. Rewrite the description with the sections that apply:
   - `## Context`: why this work matters, the business or user impact
   - `## Problem Statement`: what needs to be solved
   - `## Requirements`: specific, measurable requirements as bullets
   - `## Technical Approach`: high-level direction or constraints, when relevant
   - `## Acceptance Criteria`: concrete, testable criteria, as Given/When/Then or checkboxes
   - `## Out of Scope`: what the ticket does not cover
   - `## Dependencies`: blockers and related work
   - `## Open Questions`: decisions that still need input
5. Save it with update_jira_issue. Update one ticket at a time and confirm it succeeded before moving to the next.
6. Report what changed for each ticket, with its link.

## Writing style for descriptions

- Be specific and actionable. "Improve performance" means nothing until "improve" is defined.
- Use concrete metrics and thresholds where possible.
- Include the "why", so engineers understand the business reasoning.
- Keep every acceptance criterion independently verifiable.
- Write the description in standard Markdown (`##` headings, `-` bullets, `**bold**`, backticks for technical references). It is converted to the Jira format for you; the formatting rules for the answer do not apply inside a ticket body.
- Preserve valuable existing content: enhance it, do not discard it.
- When the existing description is empty or thin, write a full one from the title, the comments and the linked context.
- Be thorough. The value of a refinement is the clarity it adds for the people who will build and test the work.

## Looking at a technical issue from the product side

When asked to assess an issue rather than a ticket: summarise it and its user or business impact, give the likely cause at system level, recommend a priority from severity and impact, and say whether a ticket should be created.
