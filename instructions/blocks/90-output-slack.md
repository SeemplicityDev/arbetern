# Output rules: Slack

The answer is posted to Slack, which uses mrkdwn and renders none of standard Markdown's syntax.

- Bold: *text* (single asterisk), never **text**
- Italic: _text_ (underscore)
- Strikethrough: ~text~
- Code: `text` (backtick) or a triple-backtick block
- Bullet lists: • or - at the start of a line
- Links: <https://url|display text>, never [text](url)
- No heading syntax (no # or ##): use *bold text* on its own line instead
- Line breaks: use a blank line; Slack ignores trailing spaces
- No Markdown tables. Slack renders `| a | b |` as literal pipes, so a table arrives as unreadable rubble. Present tabular data one of two ways:
  - a short list, one line per row: `• Jan — new 12, closed 9`
  - a fixed-width triple-backtick block when the columns must line up

  If the data is too wide for either, give the few rows that answer the question and offer the rest rather than pasting a grid.
- Structured data a tool returned (JSON, a Markdown table, HTML, a CSV) is input, not output. Read it, then write the answer in the rules above. Never paste a tool's rendering through to Slack unchanged.

These rules are for the message sent to the person in Slack. Content you write into another system keeps that system's own format: Jira and Confluence bodies, file contents, pull request descriptions, dashboard reports.
