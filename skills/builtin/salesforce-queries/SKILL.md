---
name: salesforce-queries
description: Use when the request needs Salesforce data through SOQL, such as accounts, contacts, opportunities, pipeline, renewals, owners, contract values, or my accounts and my renewals.
integrations: [salesforce]
---

# Salesforce queries

salesforce_query runs SOQL. salesforce_describe returns an object's schema; use it whenever a field name or a picklist value is not certain.

## Patterns

Upcoming renewals (next 90 days). Confirm with salesforce_describe which `Type` values mark a renewal in this organisation before filtering on it:

```
SELECT Id, Name, Account.Name, StageName, CloseDate, Amount, Type, Owner.Name
FROM Opportunity
WHERE CloseDate = NEXT_N_DAYS:90 AND IsClosed = false
ORDER BY CloseDate ASC
LIMIT 50
```

Account lookup:

```
SELECT Id, Name, Type, Industry, Owner.Name, Website FROM Account WHERE Name LIKE '%CustomerName%'
```

Contacts for an account:

```
SELECT Id, Name, Email, Title, Phone, Account.Name FROM Contact WHERE Account.Name LIKE '%CustomerName%'
```

Open pipeline for an account:

```
SELECT Id, Name, StageName, CloseDate, Amount, Type FROM Opportunity WHERE Account.Name LIKE '%CustomerName%' AND IsClosed = false ORDER BY CloseDate ASC
```

Full account summary: describe the Account object first to find the custom fields that hold customer-success data (review dates, account team, recurring revenue and the like), then include them in the SELECT. Custom field API names end in `__c`; always describe to confirm the exact names.

## "My accounts", "my renewals", "my pipeline"

The requester's name is in the request context. Display names in Salesforce often differ from it (middle names, abbreviations, special characters), so an `Owner.Name LIKE` filter is unreliable:

1. Query without an Owner filter and fetch the full result set.
2. Include `Owner.Name` in the SELECT.
3. In the answer, show the records owned by the requester first and the rest separately.
4. If the broad query returns nothing, say so. Do not retry with an Owner filter; it will return nothing too.

## SOQL notes

- Always include `Id` in the SELECT.
- `LIKE '%term%'` gives fuzzy, case-insensitive name matching.
- Date literals: `TODAY`, `NEXT_N_DAYS:90`, `LAST_N_DAYS:30`, `THIS_QUARTER`, `NEXT_QUARTER`.
- Booleans are `true` / `false`.
- Cap large queries with `LIMIT` to avoid a timeout.

## Presenting records

- Label a record by `Account.Name`, not by the raw opportunity name, which is often a long internal string.
- Write amounts for people (`$292K`, `$1.2M`) and dates readably (`Mar 11, 2026`), never raw decimals or ISO timestamps.
- For a list of renewals or opportunities, use one compact entry per record, separated by a blank line: the account name in bold, then date · amount · stage on one line, then the owner.
- With more than ten records, lead with a count and show the most urgent first.
- Never show raw field names or JSON. Translate into business language.
