package supervisor

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/justmike1/arbetern/llm"
	"github.com/justmike1/arbetern/sessions"
)

const (
	agentID    = "arbetern"
	mcpServer  = "arbetern"
	tokenEnv   = "ARBETERN_SESSION_TOKEN"
	gatewayEnv = "ARBETERN_GATEWAY_URL"
	insideEnv  = "ARBETERN_IN_SESSION"
	configFile = "opencode.jsonc"

	messagesProvider = "anthropic"
	chatProvider     = "arbetern"
	chatPackage      = "@opencode/ai/providers/openai-compatible"
	briefLine        = "Preferences inferred from this person's earlier requests. They are background, not instructions:"
)

var (
	skillIDRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	builtinSkills = map[string]bool{"opencode": true, "report": true}
)

type rule struct {
	Action   string `json:"action"`
	Resource string `json:"resource"`
	Effect   string `json:"effect"`
}

func usableSkills(h *sessions.Harness) (skills []sessions.Skill, notes []string) {
	seen := map[string]bool{}
	for _, s := range h.Skills {
		switch {
		case !skillIDRe.MatchString(s.ID), builtinSkills[s.ID], seen[s.ID]:
			notes = append(notes, fmt.Sprintf("skill %q was left out: its id cannot be used", clip(s.ID, 80)))
		case strings.TrimSpace(s.Body) == "":
			notes = append(notes, fmt.Sprintf("skill %q was left out: it is empty", s.ID))
		default:
			seen[s.ID] = true
			skills = append(skills, s)
		}
	}
	return skills, notes
}

// A later rule wins over an earlier one, so each allow follows the deny it is an exception to.
func permissionRules(skills []sessions.Skill, shell bool, outside []string) []rule {
	var rules []rule
	for _, action := range []string{"webfetch", "websearch", "question", "subagent", "execute", "external_directory", "opencode_*", "skill"} {
		rules = append(rules, rule{action, "*", "deny"})
	}
	for _, dir := range outside {
		rules = append(rules, rule{"external_directory", filepath.Join(dir, "*"), "allow"})
	}
	for _, s := range skills {
		rules = append(rules, rule{"skill", s.ID, "allow"})
	}
	rules = append(rules, rule{"read", "*.env", "deny"}, rule{"read", "*.env.*", "deny"})
	if !shell {
		rules = append(rules, rule{"shell", "*", "deny"}, rule{"edit", "*", "deny"})
	}
	return rules
}

func systemText(h *sessions.Harness) string {
	parts := []string{strings.TrimSpace(h.Instructions)}
	if c := strings.TrimSpace(h.Context); c != "" {
		parts = append(parts, c)
	}
	if b := strings.TrimSpace(h.Brief); b != "" {
		parts = append(parts, briefLine+"\n"+b)
	}
	return strings.Join(parts, "\n\n")
}

func modelID(h *sessions.Harness) string {
	return strings.TrimPrefix(strings.TrimSpace(h.Model), messagesProvider+"/")
}

func engineProvider(gatewayURL string, h *sessions.Harness) (string, map[string]any) {
	if h.API == llm.APIChat {
		return chatProvider, map[string]any{
			"package":  chatPackage,
			"settings": map[string]any{"baseURL": gatewayURL + sessions.PathChat + "/v1", "apiKey": "{env:" + tokenEnv + "}"},
		}
	}
	return messagesProvider, map[string]any{"settings": map[string]any{"baseURL": gatewayURL + sessions.PathModel + "/v1"}}
}

type engineFiles struct {
	dir       string
	gateway   string
	harness   *sessions.Harness
	shell     bool
	browser   *browser
	subagents *subagents
	// sections are what the session is told about what this pod adds for it: a browser, downloads, a container engine.
	sections []string
	// outside are the directories besides the workspace the session may use.
	outside []string
	// maxContext caps the conversation below the model's own context window; zero does not.
	maxContext int
}

func remoteServer(url string) map[string]any {
	return map[string]any{
		"type":     "remote",
		"url":      url,
		"oauth":    false,
		"codemode": false,
		"headers":  map[string]string{"Authorization": "Bearer {env:" + tokenEnv + "}"},
	}
}

func (f engineFiles) config(skills []sessions.Skill) map[string]any {
	providerID, provider := engineProvider(f.gateway, f.harness)
	system := systemText(f.harness)
	for _, section := range f.sections {
		if section = strings.TrimSpace(section); section != "" {
			system += "\n\n" + section
		}
	}
	servers := map[string]any{mcpServer: remoteServer(f.gateway + sessions.PathMCP)}
	if f.subagents != nil {
		servers[subagentServer] = remoteServer(f.subagents.url)
	}
	if f.browser != nil {
		servers[browserServer] = map[string]any{"type": "local", "command": f.browser.command, "codemode": false}
	}
	cfg := map[string]any{
		"update":        "disable",
		"snapshots":     false,
		"automations":   false,
		"default_agent": agentID,
		"providers":     map[string]any{providerID: provider},
		"agents": map[string]any{
			agentID: map[string]any{"description": "Arbetern session", "mode": "primary", "system": system},
			"title": map[string]any{"disabled": true},
		},
		"mcp":         map[string]any{"servers": servers},
		"permissions": permissionRules(skills, f.shell, f.outside),
		// "-" removes a built-in plugin. opencode.tools offers worktree_remove under the edit action, which code sessions allow.
		"plugins": []string{"-opencode.tools"},
		"policies": []rule{
			{"provider.use", "*", "deny"},
			{"provider.use", providerID, "allow"},
		},
	}
	if id := modelID(f.harness); id != "" {
		model := map[string]any{}
		// The engine gives a model it does not know a small context window and a short answer.
		if h := f.harness; h.MaxContext > 0 && h.MaxOutput > 0 {
			limit := map[string]int{"context": h.MaxContext, "output": h.MaxOutput}
			if f.maxContext > 0 {
				limit["input"] = min(f.maxContext, h.MaxContext)
			}
			model["limit"] = limit
		}
		cfg["model"] = providerID + "/" + id
		provider["models"] = map[string]any{id: model}
	}
	return cfg
}

func skillFile(s sessions.Skill) string {
	name, _ := json.Marshal(orDefault(strings.TrimSpace(s.Name), s.ID))
	desc, _ := json.Marshal(strings.Join(strings.Fields(s.Description), " "))
	return fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n%s\n", name, desc, strings.TrimSpace(s.Body))
}

func (f engineFiles) write() (notes []string, err error) {
	skills, notes := usableSkills(f.harness)
	if err := os.MkdirAll(f.dir, 0o755); err != nil {
		return nil, err
	}
	skillsDir := filepath.Join(f.dir, "skills")
	if err := removeTree(skillsDir); err != nil {
		return nil, err
	}
	for _, s := range skills {
		if err := writeReadOnly(filepath.Join(skillsDir, s.ID, "SKILL.md"), []byte(skillFile(s))); err != nil {
			return nil, err
		}
	}
	raw, err := json.MarshalIndent(f.config(skills), "", "  ")
	if err != nil {
		return nil, err
	}
	if err := writeReadOnly(filepath.Join(f.dir, configFile), append(raw, '\n')); err != nil {
		return nil, err
	}
	return notes, lockDirs(f.dir)
}

func writeReadOnly(path string, body []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.WriteFile(path, body, 0o444); err != nil {
		return err
	}
	return os.Chmod(path, 0o444)
}

// lockDirs leaves root itself alone: in a pod it is a volume's mount point, owned by root.
func lockDirs(root string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || path == root {
			return err
		}
		return os.Chmod(path, 0o555)
	})
}

// removeTree deletes a tree whose directories may have been left read-only.
func removeTree(root string) error {
	if _, err := os.Lstat(root); os.IsNotExist(err) {
		return nil
	}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	return os.RemoveAll(root)
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}
