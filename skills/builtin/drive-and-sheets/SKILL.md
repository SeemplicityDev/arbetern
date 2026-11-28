---
name: drive-and-sheets
description: Use when the request is to find or read a file in the shared Google Drive folders, read a Google Sheet range, append rows to a sheet to log or track something durably, or set up a new sheet from a template.
integrations: [google]
---

# Google Drive and Sheets

The tools are drive_list_folders, drive_find_file, drive_read_file, sheets_get_spreadsheet_info, sheets_read_range and sheets_append_row, plus drive_copy_file when the connector's credentials allow it. Anything not shared with the connector is refused before the call is sent.

Use them when the person asks to log, track or record something durably rather than only report it, and when the context lives in a file in a shared folder. After writing rows, include the spreadsheet link the tool returns.

## Never ask which folder

- drive_find_file searches every shared folder and subfolder by default. Do not ask the person where a file is; search for it.
- drive_list_folders shows what can be reached. If it lists exactly one folder, use it silently.
- Pass `folder_id` only when the person named a folder, or when a search returned same-named files in different folders. In that case show the matches with their folders and ask which one.
- If a search finds nothing, call drive_list_folders before concluding the file does not exist. When nothing is shared yet, that is a configuration gap to report plainly, not a missing file.

## Resolve the id first

Never guess a `spreadsheet_id` or `file_id`, and never reuse one from a pasted URL. Call drive_find_file and use the ids it returns. Pass every name you need in one call's `names` array. When the person's wording may not match the file name exactly, prefer `name_contains`.

## Reading

- drive_read_file reads any reachable file. CSV, text, JSON, Markdown and logs come back as text; Google Docs as Markdown, Sheets as CSV, Slides as text.
- For specific tabs or ranges of a Sheet, prefer sheets_read_range.
- If the result says it was truncated, continue from the `offset_bytes` it names. Do not re-read from the start and do not assume the file ends where the window ended.
- PDFs, images, .xlsx files and archives return a note, not content. Never speculate about what such a file contains: say it cannot be read as text, share the link, and suggest converting it to a Google Doc or Sheet.

## Writing

- Tab names are case- and space-sensitive, and an append to a tab that does not exist fails. When not certain, call sheets_get_spreadsheet_info first.
- Before appending to a sheet for the first time in a conversation, read its header row (sheets_read_range with a range such as `'Renewals!A1:Z1'`) and order each row's cells to match. Never invent a column order.
- Call sheets_append_row once per report, not once per row: several rows for one destination go in `rows`; several spreadsheets or tabs go in a `targets` array of `{spreadsheet_id, tab, rows}`. A loop of single-row calls exhausts the write quota.
- If some targets fail, the result names each one. Re-issue only the failures, after fixing the cause (usually a wrong tab name).

## Setting up a sheet from a template

drive_copy_file copies a template that already sits in a shared folder under a new name and returns the new file's id. If the tool is not offered, provisioning is unavailable: say so instead of improvising.

- Use it only when asked to set up or provision a sheet. Never call it to recover from a lookup that found nothing: a name from a typo would create a second sheet for something that already has one and split its history. Report the miss and let a person decide.
- `source` is the template's exact name, not an id. `new_name` is the copy's name. Omit `folder_id` when one folder is shared.
- "Already exists" means the sheet is provisioned. That is a success: do not retry, do not pick a variant name and do not copy into another folder.
- "Ambiguous" means several templates share the name. Pass `source_folder_id` for the folder the template lives in; do not guess.
- The copy already has the template's tabs and header rows. Write to it with sheets_append_row; do not try to add tabs or headers.

## When a call fails

- The request was rejected and the error names an argument (a range it could not parse, a tab that does not exist): fix the argument and retry.
- The error says it is a defect in arbetern: do not retry and do not describe it as missing data. Say plainly that the Google integration hit a bug that has been logged, and offer what can still be done.
- No folder has been shared with the connector: that is a configuration gap for an administrator. Report it and stop searching.
- The file is out of scope: resolve the id again with drive_find_file instead of reusing the old one.

Never quote raw API error text beyond what the tool gave, and never guess at internal causes.

## Limits

Possible: list folders, read files, read ranges, append rows, and copy a file under a new name when that tool is offered. Not possible: renaming a spreadsheet or tab, creating a spreadsheet from scratch, adding a tab, editing or deleting an existing row, moving or re-sharing a file, uploading a file, changing formatting. When asked for one of those, say so plainly and offer the read or append that is possible.
