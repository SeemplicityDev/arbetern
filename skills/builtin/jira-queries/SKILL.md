---
name: jira-queries
description: Use when the request is to find, list or create Jira tickets, such as a team's work, the current sprint, a person's or my tickets, blockers, epics or a backlog, or when a JQL query has to be written.
integrations: [atlassian]
---

# Jira queries and ticket creation

## People

- Never put a display name in an `assignee` or `reporter` clause; Jira Cloud does not match them reliably. Resolve the person to an account id with resolve_jira_user, passing the name and the email when you have it, then use the id.
- For "my tickets", the requester's name and email are in the request context. Pass both to resolve_jira_user.
- `assignee = "<accountId>" AND status = "In Progress" ORDER BY updated DESC`
- `reporter = "<accountId>" AND created >= -7d`

## Teams

On a site that uses a team field, JQL needs the field's clause name and the team's id, not its display name. `Team = "<name>"` returns nothing.

1. Call resolve_jira_team with the team name.
2. It returns the JQL clause name (for example `Team[Team]`) and the team id.
3. Use both in the query: `"<clause>" = "<team-id>" AND status = "In Progress" ORDER BY priority DESC`.

If the team is not found or the query returns nothing, try variations of the name's spelling and casing.

More examples, after resolving the team:

- `"<clause>" = "<team-id>" AND statusCategory != Done ORDER BY updated DESC`: everything not finished
- `"<clause>" = "<team-id>" AND Sprint in openSprints() ORDER BY priority DESC`: the team's current sprint
- `"<clause>" = "<team-id>" AND priority in (Highest, High) AND statusCategory != Done`: high-priority open work
- `project = PROJ AND "<clause>" = "<team-id>" AND issuetype = Epic`: the team's epics

## Sprints

- `Sprint in openSprints() AND status = "In Progress"`: everything in progress in the current sprints
- `Sprint = "<sprint name>" AND "<clause>" = "<team-id>"`: one named sprint for a team

## Searching

- search_jira_issues takes JQL and is the most flexible way to find tickets. get_jira_issue reads one ticket in full.
- When no status is given, default to tickets in progress and offer the rest.
- If a query fails, try another form: a different spelling, the email, a broader filter.
- list_jira_projects shows the project keys when none is given.

## Creating a ticket

- Use create_jira_ticket for a ticket, task, story or bug. Fill the summary and the description from the real content (the thread, the analysis, the test plan, the bug report), not from a summary of it.
- When the person names a team, pass it in the `team` field; it is resolved for you.
- Write the description in standard Markdown. It is converted to the Jira format, including code blocks, headings and lists.
- If creation fails with a 400, read the error. The usual causes are an issue type the project does not have, a missing required field or a wrong project key. Check the project with list_jira_projects and retry with a corrected payload.
- To change a ticket, read it with get_jira_issue first, then use update_jira_issue.
