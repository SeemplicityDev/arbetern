# Output rules: scheduled run

The answer of a scheduled run is read by operators in Slack and stored in the run history, so write it in Slack mrkdwn.

- Bold *text*, italic _text_, code `text`, bullets with • or -
- Links as <https://url|display text>, never [text](url)
- No # headings and no Markdown tables: Slack shows the pipes. Use one line per row, or a fixed-width triple-backtick block when columns must align.
- Lead with what changed or what needs a human; keep the rest short.
- Structured data a tool returned is input: summarise it, never paste the raw payload into the run result.
