package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/justmike1/arbetern/integrations/figma"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/llm"
)

const (
	defaultFigmaDepth   = 4
	maxFigmaDepth       = 10
	maxFigmaNodes       = 10
	defaultFigmaScale   = 2.0
	defaultFigmaThreads = 20
	maxFigmaThreads     = 100
)

var figmaFormats = map[string]bool{"png": true, "jpg": true, "svg": true, "pdf": true}

const (
	figmaFileParam    = `"file":{"type":"string","description":"The Figma link as it was shared (figma.com/design/…, /file/…, /board/…, /proto/…) or a file key."}`
	figmaNodeIDsParam = `"node_ids":{"type":"array","items":{"type":"string"},"description":"Up to 10 node ids, as 1:2 or 1-2. Omit when the link selects a node (node-id=…)."}`
)

type figmaArgs struct {
	File     string   `json:"file"`
	NodeIDs  []string `json:"node_ids"`
	Depth    flexInt  `json:"depth"`
	Format   string   `json:"format"`
	Scale    float64  `json:"scale"`
	OpenOnly bool     `json:"open_only"`
	Limit    flexInt  `json:"limit"`
	Query    string   `json:"query"`
	Team     string   `json:"team"`
	Folder   string   `json:"folder"`
}

func (h *GeneralHandler) figmaTools() []llm.Tool {
	if !h.figmaClient.Ready() {
		return nil
	}
	return []llm.Tool{
		functionTool(ToolFigmaGetFile,
			"Outline of a Figma file: name, version, last change and link, then every page with its top-level frames (type, name, node id, size, dev status). Start here when a shared link selects no node, then pass node ids to figma_get_nodes.",
			`{"type":"object","properties":{`+figmaFileParam+`},"required":["file"]}`),
		functionTool(ToolFigmaGetNodes,
			"Design details of Figma nodes as an indented outline, one node per line: type, name, id, size, text and font, auto-layout (direction, gap, padding, alignment, sizing), fills and strokes as hex, corner radius, opacity, the component an instance comes from with its property values, named styles and dev status. Use it to describe or implement a screen or component. Ask for frames rather than whole pages; a large subtree is cut off with a count of the nodes left out.",
			`{"type":"object","properties":{`+figmaFileParam+`,`+figmaNodeIDsParam+`,
				"depth":{"type":"integer","description":"Levels below each node to include, 1-10. Default 4."}
			},"required":["file"]}`),
		functionTool(ToolFigmaRenderNodes,
			"Render Figma nodes to images and return one link per node, valid for up to 30 days. Use it when the person wants to see or share a frame, icon or component.",
			`{"type":"object","properties":{`+figmaFileParam+`,`+figmaNodeIDsParam+`,
				"format":{"type":"string","enum":["png","jpg","svg","pdf"],"description":"Image format. Default png."},
				"scale":{"type":"number","description":"Scale factor for png and jpg, 0.01-4. Default 2."}
			},"required":["file"]}`),
		functionTool(ToolFigmaGetComments,
			"Comment threads on a Figma file, newest first: author, time, open or resolved, the node a comment is pinned to, and the replies. Use it for design feedback, open questions or review status.",
			`{"type":"object","properties":{`+figmaFileParam+`,
				"open_only":{"type":"boolean","description":"Only threads that are not resolved."},
				"limit":{"type":"integer","description":"Threads to show, 1-100. Default 20."}
			},"required":["file"]}`),
		functionTool(ToolFigmaGetComponents,
			"Components and styles a Figma file publishes to its team library: name, node id, page and frame, description, and the type of each style. Use it for design-system questions, such as which button variants or color styles exist.",
			`{"type":"object","properties":{`+figmaFileParam+`,
				"query":{"type":"string","description":"Keep only names that contain this text."}
			},"required":["file"]}`),
		functionTool(ToolFigmaListFolders,
			"Folders of a Figma team (what Figma used to call projects), or the subfolders of a folder, with their ids; figma_list_folder_files lists a folder's files. With neither team nor folder it lists the teams this deployment is set up with. Figma cannot discover teams, so when none is set up, ask for a team link.",
			`{"type":"object","properties":{
				"team":{"type":"string","description":"A team link (figma.com/files/team/<id>/…) or a team id. Omit for the configured teams."},
				"folder":{"type":"string","description":"A folder id or link, to list its subfolders instead of a team's folders."}
			}}`),
		functionTool(ToolFigmaListFolderFiles,
			"Files directly in a Figma folder, most recently changed first, with their keys and links.",
			`{"type":"object","properties":{
				"folder":{"type":"string","description":"A folder id from figma_list_folders, or a folder link."}
			},"required":["folder"]}`),
	}
}

func functionTool(name, description, params string) llm.Tool {
	return llm.Tool{Type: "function", Function: llm.ToolFunction{Name: name, Description: description, Parameters: json.RawMessage(params)}}
}

func (h *GeneralHandler) executeFigmaTool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	if toolIntegration[name] != integrationFigma {
		return "", false
	}
	if errMsg := requireReady("Figma", h.figmaClient); errMsg != "" {
		return errMsg, true
	}
	args, errMsg := parseToolArgs[figmaArgs](argsJSON)
	if errMsg != "" {
		return errMsg, true
	}
	out, err := h.runFigmaTool(ctx, name, args)
	if err != nil {
		return integrationToolErr(integrationFigma, "running "+name, userID, channelID, err), true
	}
	callLogger(userID, channelID).Info("a Figma tool answered", logs.ToolAttr(name), logs.CharsAttr(len(out)))
	return out, true
}

func (h *GeneralHandler) runFigmaTool(ctx context.Context, name string, a figmaArgs) (string, error) {
	c := h.figmaClient
	switch name {
	case ToolFigmaListFolders:
		if strings.TrimSpace(a.Folder) != "" {
			folder, err := figma.ParseFolder(a.Folder)
			if err != nil {
				return "", err
			}
			l, err := c.Subfolders(ctx, folder)
			if err != nil {
				return "", err
			}
			return figma.FormatFolders("Folder", l), nil
		}
		teams, err := figmaTeams(c, a.Team)
		if err != nil {
			return "", err
		}
		var sb strings.Builder
		for _, team := range teams {
			l, err := c.TeamFolders(ctx, team)
			if err != nil {
				return "", fmt.Errorf("team %s: %w", team, err)
			}
			sb.WriteString(figma.FormatFolders("Team", l))
		}
		return sb.String(), nil
	case ToolFigmaListFolderFiles:
		folder, err := figma.ParseFolder(a.Folder)
		if err != nil {
			return "", err
		}
		f, err := c.FolderFiles(ctx, folder)
		if err != nil {
			return "", err
		}
		return figma.FormatFolderFiles(f), nil
	}

	ref, err := figma.ParseFile(a.File)
	if err != nil {
		return "", err
	}
	switch name {
	case ToolFigmaGetFile:
		f, err := c.File(ctx, ref.Key)
		if err != nil {
			return "", err
		}
		return figma.FormatFile(ref.Key, f), nil
	case ToolFigmaGetNodes:
		ids, err := figmaNodeIDs(ref, a.NodeIDs)
		if err != nil {
			return "", err
		}
		depth := int(a.Depth)
		if depth <= 0 {
			depth = defaultFigmaDepth
		}
		n, err := c.Nodes(ctx, ref.Key, ids, min(depth, maxFigmaDepth))
		if err != nil {
			return "", err
		}
		return figma.FormatNodes(ref.Key, n, ids), nil
	case ToolFigmaRenderNodes:
		ids, err := figmaNodeIDs(ref, a.NodeIDs)
		if err != nil {
			return "", err
		}
		format := a.Format
		if format == "" {
			format = "png"
		}
		if !figmaFormats[format] {
			return "", fmt.Errorf("format %q is not one of png, jpg, svg or pdf", format)
		}
		scale := a.Scale
		if scale <= 0 {
			scale = defaultFigmaScale
		}
		urls, err := c.RenderImages(ctx, ref.Key, ids, format, max(0.01, min(scale, 4)))
		if err != nil {
			return "", err
		}
		return figma.FormatImages(ids, urls), nil
	case ToolFigmaGetComments:
		comments, err := c.Comments(ctx, ref.Key)
		if err != nil {
			return "", err
		}
		limit := int(a.Limit)
		if limit <= 0 {
			limit = defaultFigmaThreads
		}
		return figma.FormatComments(comments, a.OpenOnly, min(limit, maxFigmaThreads)), nil
	case ToolFigmaGetComponents:
		comps, styles, err := c.Library(ctx, ref.Key)
		if err != nil {
			return "", err
		}
		return figma.FormatLibrary(comps, styles, a.Query), nil
	}
	return "", fmt.Errorf("%s is not a Figma tool", name)
}

func figmaTeams(c *figma.Client, given string) ([]string, error) {
	if strings.TrimSpace(given) == "" {
		if teams := c.Teams(); len(teams) > 0 {
			return teams, nil
		}
		return nil, errors.New("no team was named and none is configured for this deployment; ask for a team link (figma.com/files/team/<id>/…)")
	}
	team, err := figma.ParseTeam(given)
	if err != nil {
		return nil, err
	}
	return []string{team}, nil
}

func figmaNodeIDs(ref figma.FileRef, given []string) ([]string, error) {
	ids := ref.NodeIDs
	if len(given) > 0 {
		ids = make([]string, 0, len(given))
		for _, s := range given {
			id, err := figma.ParseNodeID(s)
			if err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
	}
	switch {
	case len(ids) == 0:
		return nil, errors.New("pass node_ids, or a link that selects a node (node-id=…); figma_get_file lists a file's frames")
	case len(ids) > maxFigmaNodes:
		return nil, fmt.Errorf("at most %d node ids fit in one call", maxFigmaNodes)
	}
	return ids, nil
}
