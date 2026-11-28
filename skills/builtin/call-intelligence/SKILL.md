---
name: call-intelligence
description: Use when the request is about recorded customer or sales calls and meetings in Chorus, such as recent calls for a customer, call summaries, action items, trackers, deal activity, or sales qualification from a call.
integrations: [chorus]
---

# Call intelligence

## Tools

- chorus_list_conversations is the entry point for every question: it lists and searches conversations (meetings, calls, recordings, emails). It filters by date range (`min_date` / `max_date`, ISO-8601 such as `2026-02-01T00:00:00Z`), duration, engagement type, participant email, owner user or team id, engagement ids and disposition, and can include trackers. It returns compact summaries with notes, action items, participants, trackers and opportunity information. Pass only the filters the request needs.
- chorus_get_conversation returns the full detail of one conversation by id: recording analytics, deal and account, participants with roles and titles, trackers, action items, metrics and the summary. Use it after the list to go deeper into one call.
- chorus_get_sales_qualification returns a qualification analysis already extracted for a recording. Check it before creating a new one.
- chorus_create_sales_qualification extracts the organisation's sales qualification framework from a call transcript by recording id, with supporting quotes from the call.
- chorus_writeback_crm writes qualification-derived field updates back to the CRM. Give it the meeting id, the opportunity id and the list of field changes (field_name, new_value, previous_value).

There is no separate deals endpoint. Deal data is embedded in the conversations: for a question about deals, list the conversations for the period and take the linked opportunity names and ids from the results.

## Patterns

- Recent meetings for a customer: list with a date range and `participants_email` for the customer's contact, or a user or team id for one representative or team.
- Call deep-dive: list first, then read the conversation for the summary, participants, trackers (pricing, competitors, objections), action items and metrics.
- Highlight commitments made, risks raised and competitor mentions.

## Together with the CRM

For a full deal picture:

1. List the recent conversations and take the embedded deal information.
2. Read the amounts, stage, close date and type from the CRM.
3. Cross-reference by account name and present one view.
