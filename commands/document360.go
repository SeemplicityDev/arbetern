package commands

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/justmike1/arbetern/integrations/document360"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/llm"
)

func (h *GeneralHandler) document360Tools() []llm.Tool {
	var tools []llm.Tool
	// Document360 (read-only) is offered once the key was accepted, so the
	// tools never advertise themselves while the project is unresolved.
	if h.document360Client != nil && h.document360Client.Ready() {
		tools = append(tools,
			llm.Tool{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        ToolDocument360ListWorkspaces,
					Description: "List the workspaces (knowledge-base versions) in the Document360 project, with their IDs and which one is the default. Takes no arguments. Every other document360_* tool uses the default workspace when workspace_id is omitted, so call this only when the user names a specific version/workspace or a search should target a non-default one.",
					Parameters:  json.RawMessage(`{"type":"object","properties":{}}`),
				},
			},
			llm.Tool{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        ToolDocument360Search,
					Description: "Keyword search across the PUBLISHED, visible articles of a Document360 workspace. This is the primary tool for answering 'what do our docs say about X' / 'is there a help article on Y'. ALWAYS pass every phrasing you want to try in ONE call via 'queries' (up to 3) — they run in parallel and their hits are merged and de-duplicated, so three phrasings cost one round instead of three. Set include_content=true to get the top hits' article text inline, which usually answers the question with no follow-up call at all; leave it false only when you want a cheap list of titles. Use short keyword phrases (product feature, error text, customer-facing term), not full sentences. If nothing matches, try different keywords once, then browse with document360_list_categories. Drafts and unpublished articles are never returned.",
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"queries":{"type":"array","items":{"type":"string"},"description":"Up to 3 keyword phrasings of the SAME question, searched in parallel and merged. Prefer this over repeated calls."},
							"query":{"type":"string","description":"A single keyword phrase. Use 'queries' instead when you have more than one phrasing."},
							"include_content":{"type":"boolean","description":"When true, the article text of the top hits is returned inline (excerpted). Use it whenever you intend to read the results — it saves a whole round of document360_get_article calls."},
							"content_limit":{"type":"integer","description":"How many top hits to inline content for when include_content is true, 1-5. Default 3."},
							"workspace_id":{"type":"string","description":"Optional workspace ID, slug or name from document360_list_workspaces. Omit for the default workspace."},
							"lang_code":{"type":"string","description":"Optional language code such as 'en' or 'pt-BR'. Omit for the workspace default."},
							"page":{"type":"integer","description":"1-based results page. Omit for the first page."},
							"page_size":{"type":"integer","description":"Results per page, 1-100. Default 10."}
						}
					}`),
				},
			},
			llm.Tool{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        ToolDocument360ListCategories,
					Description: "List the full category tree of a Document360 workspace (nested, with category IDs). Use it to understand how the knowledge base is organised or to find the right section when a keyword search is too broad; then pass a category id to document360_list_articles.",
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"workspace_id":{"type":"string","description":"Optional workspace ID, slug or name. Omit for the default workspace."},
							"lang_code":{"type":"string","description":"Optional language code such as 'en'. Omit for the workspace default."}
						}
					}`),
				},
			},
			llm.Tool{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        ToolDocument360ListArticles,
					Description: "List articles in a Document360 workspace with their article_ids, status and last-updated date, newest pages first as stored. Pass category_id (from document360_list_categories) to narrow to one category — the tool scans the workspace and keeps only that category's articles. Without a category it returns one page; pass page to walk further. Use document360_get_article to read any listed article.",
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"workspace_id":{"type":"string","description":"Optional workspace ID, slug or name. Omit for the default workspace."},
							"category_id":{"type":"string","description":"Optional category ID to filter by."},
							"lang_code":{"type":"string","description":"Optional language code such as 'en'."},
							"page":{"type":"integer","description":"1-based page when no category_id is given. Omit for the first page."},
							"page_size":{"type":"integer","description":"Articles per page when no category_id is given, 1-100. Default 25."}
						}
					}`),
				},
			},
			llm.Tool{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        ToolDocument360GetArticle,
					Description: "Read Document360 articles by ID: title, status, public link and the latest PUBLISHED body as text (snippets and variables resolved). Pass EVERY article you want in one call via 'article_ids' (up to 5) — they are fetched in parallel and one unreadable article no longer costs a whole round. Use after document360_search or document360_list_articles. Quote or summarise from the returned text and include the article link in your answer. An article reported as unreadable is stale or out of scope: pick a different hit rather than requesting that same ID again. Long bodies are truncated with a note, and the per-article budget shrinks as the batch grows.",
					Parameters: json.RawMessage(`{
						"type":"object",
						"properties":{
							"article_ids":{"type":"array","items":{"type":"string"},"description":"Up to 5 article IDs (UUIDs) from search hits or a listing, read in parallel. Prefer this over repeated single calls."},
							"article_id":{"type":"string","description":"A single article ID. Use 'article_ids' instead when you need more than one."},
							"lang_code":{"type":"string","description":"Optional language code such as 'en'. Omit for the project default."}
						}
					}`),
				},
			},
		)
	}
	return tools
}

func (h *GeneralHandler) executeDocument360Tool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	switch name {
	case ToolDocument360ListWorkspaces:
		if errMsg := requireReady("Document360", h.document360Client); errMsg != "" {
			return errMsg, true
		}
		list, err := h.document360Client.ListWorkspaces(ctx)
		if err != nil {
			return integrationToolErr(integrationDocument360, "listing Document360 workspaces", userID, channelID, err), true
		}
		callLogger(userID, channelID).Info("listed Document360 workspaces", logs.CountAttr(len(list)))
		return document360.FormatWorkspaces(h.document360Client.ProjectLabel(), list), true

	case ToolDocument360Search:
		if errMsg := requireReady("Document360", h.document360Client); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			Queries        []string `json:"queries"`
			Query          string   `json:"query"`
			IncludeContent bool     `json:"include_content"`
			ContentLimit   int      `json:"content_limit"`
			WorkspaceID    string   `json:"workspace_id"`
			LangCode       string   `json:"lang_code"`
			Page           int      `json:"page"`
			PageSize       int      `json:"page_size"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		queries := append([]string{}, args.Queries...)
		if strings.TrimSpace(args.Query) != "" {
			queries = append(queries, args.Query)
		}
		if len(queries) == 0 {
			return "Error: pass queries (up to 3 phrasings) or query.", true
		}
		res, err := h.document360Client.Search(ctx, document360.SearchOptions{
			WorkspaceRef:   args.WorkspaceID,
			Queries:        queries,
			LangCode:       args.LangCode,
			Page:           args.Page,
			PageSize:       args.PageSize,
			IncludeContent: args.IncludeContent,
			ContentLimit:   args.ContentLimit,
		})
		if err != nil {
			return integrationToolErr(integrationDocument360, "searching Document360", userID, channelID, err), true
		}
		callLogger(userID, channelID).Info("searched Document360", workspaceAttr(res.Workspace.ID), queryCountAttr(len(res.Queries)), logs.CountAttr(len(res.Hits)), mergedAttr(res.Duplicates), inlinedAttr(res.ContentRead), failedAttr(len(res.Failed)))
		return document360.FormatSearch(res), true

	case ToolDocument360ListCategories:
		if errMsg := requireReady("Document360", h.document360Client); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			WorkspaceID string `json:"workspace_id"`
			LangCode    string `json:"lang_code"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		ws, tree, err := h.document360Client.ListCategories(ctx, args.WorkspaceID, args.LangCode)
		if err != nil {
			return integrationToolErr(integrationDocument360, "listing Document360 categories", userID, channelID, err), true
		}
		callLogger(userID, channelID).Info("listed Document360 categories", workspaceAttr(ws.ID), logs.CountAttr(len(tree)))
		return document360.FormatCategories(ws, tree), true

	case ToolDocument360ListArticles:
		if errMsg := requireReady("Document360", h.document360Client); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			WorkspaceID string `json:"workspace_id"`
			CategoryID  string `json:"category_id"`
			LangCode    string `json:"lang_code"`
			Page        int    `json:"page"`
			PageSize    int    `json:"page_size"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		list, err := h.document360Client.ListArticles(ctx, args.WorkspaceID, args.CategoryID, args.LangCode, args.Page, args.PageSize)
		if err != nil {
			return integrationToolErr(integrationDocument360, "listing Document360 articles", userID, channelID, err), true
		}
		callLogger(userID, channelID).Info("listed Document360 articles", workspaceAttr(list.Workspace.ID), categoryAttr(args.CategoryID), logs.CountAttr(len(list.Articles)), scannedAttr(list.Scanned), cachedAttr(list.Cached))
		return document360.FormatArticles(list), true

	case ToolDocument360GetArticle:
		if errMsg := requireReady("Document360", h.document360Client); errMsg != "" {
			return errMsg, true
		}
		args, errMsg := parseToolArgs[struct {
			ArticleIDs []string `json:"article_ids"`
			ArticleID  string   `json:"article_id"`
			LangCode   string   `json:"lang_code"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		ids := append([]string{}, args.ArticleIDs...)
		if strings.TrimSpace(args.ArticleID) != "" {
			ids = append(ids, args.ArticleID)
		}
		if len(ids) == 0 {
			return "Error: pass article_ids (up to 5) or article_id.", true
		}
		results, err := h.document360Client.GetArticles(ctx, ids, args.LangCode)
		if err != nil {
			return integrationToolErr(integrationDocument360, "reading the Document360 articles", userID, channelID, err), true
		}
		read, chars := 0, 0
		for _, r := range results {
			if r.Err != nil {
				callLogger(userID, channelID).Warn("a Document360 article could not be read", articleAttr(r.ID), logs.DetailAttr(document360.ErrorDetail(r.Err)))
				continue
			}
			read++
			chars += len(r.Article.PlainContent())
		}
		callLogger(userID, channelID).Info("read Document360 articles", logs.CountAttr(len(results)), succeededAttr(read), logs.CharsAttr(chars))
		return document360.FormatArticleBatch(results), true

	default:
		return "", false
	}
}
