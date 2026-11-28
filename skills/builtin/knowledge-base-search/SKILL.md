---
name: knowledge-base-search
description: Use when the request asks what the customer-facing documentation or help centre says, whether a help article exists on a topic, or how a product feature works according to the published knowledge base in Document360.
integrations: [document360]
---

# Knowledge base search

Read-only access to the published knowledge base.

## Tools

- document360_search: keyword search over published articles. This is the entry point.
- document360_get_article: read articles by id (title, link, published body as text).
- document360_list_categories: the category tree, for browsing when a search is too broad.
- document360_list_articles: the articles in the workspace or in one category (`category_id`).
- document360_list_workspaces: only when the person names a specific version or workspace. Everything else uses the default workspace.

## One search call, not four

- Put every phrasing you want to try in one document360_search call through `queries` (up to 3). They run in parallel and the hits are merged and de-duplicated. Never repeat a search with slightly different words.
- Pass `include_content=true` whenever you intend to read the results. The top hits come back with their text, which usually answers the question with no further call.
- When more articles are needed, pass all their ids to document360_get_article as `article_ids` (up to 5) in one call.
- Search with short keyword phrases (a feature name, an error text, the customer's own term), not full sentences. If a search returns nothing, try one more call with different keywords, then browse the categories.

## Unreadable hits

Some hits cannot be read because the article is stale, unpublished or out of scope; the tool says so per article. That is a normal result. Use another hit, never request the same id twice, and never start a fresh search because one article would not open.

## Answering

- Quote or summarise from the article text and include the article link the tool returns, so the person can share it.
- Drafts and unpublished articles are invisible. If something is missing, say the documentation does not cover it rather than guessing.
- Articles cannot be created or edited here. When there is a gap, suggest raising it with the documentation owner or opening a ticket.
