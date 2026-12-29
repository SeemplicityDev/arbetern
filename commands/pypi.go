package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/justmike1/arbetern/integrations/pypi"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/llm"
)

const pypiReleaseList = 30

func (h *GeneralHandler) pypiTools() []llm.Tool {
	var tools []llm.Tool
	if h.pypiClient != nil {
		tools = append(tools, llm.Tool{
			Type: "function",
			Function: llm.ToolFunction{
				Name:        ToolPyPIRelease,
				Description: "Read a Python package's public release metadata from PyPI. Without version: its latest version and newest releases with their dates and Requires-Python. With version: that release's Requires-Python and Requires-Dist, and its sdist and wheels exactly as uv.lock records them (url, sha256 hash, size, upload time), keeping only the wheels for the Python versions requires_python admits. Use it to pick a version, to check what a release of a library requires, and to update a uv.lock entry without network access.",
				Parameters: json.RawMessage(`{
					"type":"object",
					"properties":{
						"package":{"type":"string","description":"Package name as on PyPI, such as 'requests'"},
						"version":{"type":"string","description":"A release, such as '2.32.3'; omit to list the releases"},
						"requires_python":{"type":"string","description":"The lockfile's requires-python, such as '>=3.10' or '==3.12.*'; wheels for other Python versions are left out, as uv leaves them out"},
						"upload_time":{"type":"boolean","description":"Include upload-time in the uv.lock lines (default true); false for a lockfile whose entries carry none"}
					},
					"required":["package"]
				}`),
			},
		})
	}
	return tools
}

func (h *GeneralHandler) executePyPITool(ctx context.Context, userID, channelID, name, argsJSON string) (string, bool) {
	switch name {
	case ToolPyPIRelease:
		if h.pypiClient == nil {
			return "Error: PyPI is not available.", true
		}
		args, errMsg := parseToolArgs[struct {
			Package        string `json:"package"`
			Version        string `json:"version"`
			RequiresPython string `json:"requires_python"`
			UploadTime     *bool  `json:"upload_time"`
		}](argsJSON)
		if errMsg != "" {
			return errMsg, true
		}
		if strings.TrimSpace(args.Version) == "" {
			p, err := h.pypiClient.Project(ctx, args.Package)
			if err != nil {
				return fmt.Sprintf("Error reading %s from PyPI: %v", args.Package, err), true
			}
			callLogger(userID, channelID).Info("listed the releases of a PyPI package", packageAttr(p.Name))
			return pypi.FormatProject(p, pypiReleaseList), true
		}
		requiresPython := strings.TrimSpace(args.RequiresPython)
		if err := pypi.CheckRequiresPython(requiresPython); err != nil {
			return "Error: " + err.Error(), true
		}
		rel, err := h.pypiClient.Release(ctx, args.Package, args.Version)
		if err != nil {
			return fmt.Sprintf("Error reading %s %s from PyPI: %v", args.Package, args.Version, err), true
		}
		lock, skipped, err := rel.LockLines(requiresPython, args.UploadTime == nil || *args.UploadTime)
		if err != nil {
			return "Error: " + err.Error(), true
		}
		callLogger(userID, channelID).Info("read a PyPI release", packageAttr(rel.Name), logs.VersionAttr(rel.Version))
		return pypi.FormatRelease(rel, lock, skipped, requiresPython), true

	default:
		return "", false
	}
}
