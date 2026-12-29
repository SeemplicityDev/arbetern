package commands

import (
	"context"
	"fmt"
	"strings"

	"github.com/justmike1/arbetern/llm"
)

const guideToolParams = `{"type":"object","properties":{` +
	`"topic":{"type":"string","description":"The guide to read, by its topic. Leave it out for the list of guides with what each covers."},` +
	`"section":{"type":"string","description":"A heading of that guide: only the text under it is returned. A long guide is answered with its headings first; read it one section at a time."},` +
	`"search":{"type":"string","description":"Words to look for in every guide, instead of a topic: the sections that hold them all are listed."}}}`

func (h *GeneralHandler) guideTools() []llm.Tool {
	if h.guides == nil {
		return nil
	}
	description := "Read arbetern's own guides: how sessions, workflows, dashboards, projects, skills, connections, the access policy, " +
		"the audit log and each integration work, and how a deployment is set up. Use it before answering a question about arbetern " +
		"or changing one of its workflows, dashboards, projects or skills. Topics: " + strings.Join(h.guides.Topics(), ", ") + "."
	return []llm.Tool{functionTool(ToolReadPlatformGuide, description, guideToolParams)}
}

func (h *GeneralHandler) executeGuideTool(_ context.Context, _, _, name, argsJSON string) (string, bool) {
	if name != ToolReadPlatformGuide || h.guides == nil {
		return "", false
	}
	var args struct {
		Topic   string `json:"topic"`
		Section string `json:"section"`
		Search  string `json:"search"`
	}
	if strings.TrimSpace(argsJSON) != "" {
		if msg := unmarshalArgs(argsJSON, &args); msg != "" {
			return msg, true
		}
	}
	topic, section, search := strings.TrimSpace(args.Topic), strings.TrimSpace(args.Section), strings.TrimSpace(args.Search)
	switch {
	case search != "":
		hits := h.guides.Find(search)
		if len(hits) == 0 {
			return fmt.Sprintf("No guide holds all of %q. Search for fewer words, or call without arguments for the list of guides.", search), true
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Sections that hold %q, each read with its topic and section:\n", search)
		for _, hit := range hits {
			fmt.Fprintf(&b, "- topic %q, section %q: %s\n", hit.Topic, hit.Section, hit.Snippet)
		}
		return b.String(), true
	case topic == "":
		return "arbetern's guides, each read by its topic:\n" + h.guides.Index(), true
	case section != "":
		if text, ok := h.guides.Section(topic, section); ok {
			return text, true
		}
		if outline, ok := h.guides.Read(topic); ok {
			return fmt.Sprintf("The guide %q has no one section named %q. Its text and headings:\n\n%s", topic, section, outline), true
		}
	default:
		if text, ok := h.guides.Read(topic); ok {
			return text, true
		}
	}
	return fmt.Sprintf("There is no guide %q. The guides are: %s.", topic, strings.Join(h.guides.Topics(), ", ")), true
}
