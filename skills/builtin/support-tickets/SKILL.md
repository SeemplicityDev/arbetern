---
name: support-tickets
description: Use when the request is about customer support tickets in Freshdesk, such as a customer's open tickets, support volume, the detail of one ticket, or recording an internal note or tag on a ticket.
integrations: [freshworks]
---

# Support tickets

## Tools

- freshdesk_list_ticket_fields lists the ticket fields. Use it to find the exact `cf_<name>` key of a custom field.
- freshdesk_search_tickets searches with the Freshdesk filter syntax. It has no free-text search, and `company`, `subject`, `name` and `email` are not searchable fields: they return an error, so never guess them.
- freshdesk_list_tickets lists recent tickets, optionally by an exact `requester_email`.
- freshdesk_get_ticket returns one ticket in full.
- freshdesk_add_note adds a private note. It is internal only, is never shown to the requester and notifies nobody. Use it to record an assessment on the ticket, with the references that back it.
- freshdesk_add_tags adds tags and keeps the existing ones.

There is no public reply tool. A customer can never be answered through these tools.

## Scoping to a customer

1. Call freshdesk_list_ticket_fields once and find the custom field the organisation uses for the customer.
2. Search with that key: `cf_<key>:'<Customer>'`. If the result is empty, retry with the value upper-cased or title-cased.
3. Only when no such field exists, fall back to a numeric `company_id:<id>` or an exact requester email.

Use the support desk for volume and open-ticket questions, and combine it with the issue tracker for the full picture of a customer's open issues.

## Processing tickets once

Re-adding a tag writes nothing, so a tag is a reliable processed-once marker. Write the note first and add the tag last, then pass the tag as `exclude_tags` to freshdesk_search_tickets on the next run so handled tickets are skipped. A ticket that fails part-way stays untagged and is picked up again.
