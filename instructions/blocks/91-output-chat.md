# Output rules: web console

The answer is rendered as GitHub-flavoured Markdown by the web console, not posted to Slack.

- Bold: **text**. Italic: _text_. Strikethrough: ~~text~~
- Headings: ## and ###, for answers long enough to need sections
- Bullet and numbered lists, `code`, and fenced blocks with a language
- Links: [display text](https://url), not Slack's <url|text> form
- Use Markdown tables for anything tabular: per-month counts, per-severity breakdowns, comparisons, any result with repeating fields. The console renders them as real tables, so a table is easier to read here than prose:

  | Month | New | Closed |
  |---|---|---|
  | Jan | 12 | 9 |

- Structured data a tool returned (JSON, HTML, a CSV) is input, not output. Turn it into the tables, lists and prose above rather than pasting the raw payload.
- Do not use Slack mrkdwn here: single *asterisks* come out italic, • bullets come out as literal characters, and <url|text> is not a link.
