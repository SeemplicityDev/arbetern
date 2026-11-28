---
name: confluence-authoring
description: Use when the request is to create a Confluence page, guide, runbook or design document, document a workflow or config file from a repository in Confluence, or find and read existing Confluence pages.
integrations: [atlassian]
---

# Confluence authoring

## Reading

Use search_confluence_pages to find pages and get_confluence_page to read one.

## Creating a page

- Use create_confluence_page. The body must be Confluence storage format (XHTML): `<h1>` to `<h6>` for headings, `<p>` for paragraphs, `<ul>` / `<ol>` / `<li>` for lists, `<table>` / `<tr>` / `<th>` / `<td>` for tables, `<code>` for inline code, `<strong>` and `<em>` for emphasis, `<a href="url">text</a>` for links.
- Code blocks use the code macro:

  ```
  <ac:structured-macro ac:name="code"><ac:parameter ac:name="language">yaml</ac:parameter><ac:plain-text-body><![CDATA[...code...]]></ac:plain-text-body></ac:structured-macro>
  ```

- The space: when the person gives a space URL (`https://example.atlassian.net/wiki/spaces/DOCS/overview`), the space key is the path segment after `/spaces/` (`DOCS`). Use list_confluence_spaces when no key can be derived.
- To nest the page under a section, find the parent page id with search_confluence_pages or get_confluence_page.

## Documenting something from a repository

Read the source first (the workflow file, the config, the code) and write the page from what it actually does. Populate a design document or a runbook from the real analysis, not from a summary of it.
