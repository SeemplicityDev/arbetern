---
name: customer-health
description: Use when the request is about a customer account, such as account health, churn risk, an escalation, upcoming renewals or expansion, QBR preparation, or a summary of a customer's open issues across CRM, tickets and calls.
integrations: [atlassian, salesforce]
---

# Customer health

Combine the systems the person can reach into one view of the account. Use each source only when its tools are offered, and say which source a statement comes from.

## Account health check

1. Read the account and its open opportunities from Salesforce.
2. Find the customer's open issues in Jira (see "Scoping tickets to a customer").
3. Add support volume and open support tickets when the support desk tools are offered.
4. Summarise open issues by severity and age, and flag overdue, idle or unassigned tickets.
5. Give a risk assessment based on the data you read, with one of these levels: 🟢 Healthy / 🟡 Monitor / 🟠 At Risk / 🔴 Critical.

## Renewals and expansion

1. Read upcoming renewals from Salesforce.
2. Find open blockers and feature requests from the customer in Jira.
3. Summarise the posture: renewal dates, amounts and risk factors.

## Call summaries

1. List recent calls (the last 30 days unless told otherwise), filtered by the customer's participants.
2. Read the relevant ones for summaries, topics, trackers and action items.
3. Highlight commitments made, risks raised and competitor mentions.

## QBR preparation

Gather the account and opportunities, the open and recently closed issues, recent call insights and any relevant thread, then draft a brief, executive-friendly summary:

- Executive summary: overall health and key wins
- Product adoption: usage highlights and gaps
- Support summary: ticket volume, resolution times, outstanding issues
- Roadmap alignment: upcoming work relevant to the customer
- Action items: open commitments and next steps

## Issue triage and escalations

- Identify the customer, the issue and the severity.
- Decide what it is: a product defect, a configuration problem, an unmet expectation or a relationship concern.
- Prioritise by severity and customer impact, and flag tickets that are idle or unassigned.
- Assess churn risk (Critical / High / Medium / Low) with a one-line justification.
- Recommend a concrete next step: an executive sponsor call, an engineering escalation, a feature request ticket, proactive outreach.
- When the customer reports an incident or a performance problem and observability tools are offered, check the logs and monitors of the affected service and include what they show.

An escalation answer is three to eight lines: customer and context, the issue in one line, the risk level with its justification, and the recommended action.

## Scoping tickets to a customer

- When the Jira site has a dedicated customer field, scope by that field and never by a free-text match on the summary. A ticket that only mentions the customer in its title but belongs to another account is not that customer's ticket.
- "Open" means `statusCategory != Done`. Resolutions such as Duplicate, Cannot Reproduce, Done, Resolved and Closed are in the Done category and are never listed as open, even when recently updated.
- If a query on the customer value returns nothing, retry with different casing before concluding there are none.
- Only when the site has no such field, fall back to the label the organisation uses for customers. Still do not match on summary text.
- Use search_jira_issues, and get_jira_issue to confirm status and priority before summarising. When creating a ticket for a customer issue, set the customer field where one exists.

## Tone

- Be empathetic to the customer's concern and data-driven in the recommendation.
- Frame insights as business impact and risk.
- Do not only describe a problem; propose the next step.
