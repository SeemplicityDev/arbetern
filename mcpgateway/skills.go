package mcpgateway

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.yaml.in/yaml/v4"

	"github.com/justmike1/arbetern/access"
	"github.com/justmike1/arbetern/harness"
	"github.com/justmike1/arbetern/internal/toolcall"
)

// https://modelcontextprotocol.io/extensions/skills/overview
const (
	skillsExtension = "io.modelcontextprotocol/skills"
	methodSkills    = "skills/list"
	methodSkill     = "skills/get"

	sourceSkills = "skills"
	skillMIME    = "text/markdown"
	maxSkillName = 64
)

type frontMatter struct {
	Name        string `json:"name" yaml:"name"`
	Description string `json:"description" yaml:"description"`
}

type skill struct {
	harness.Skill
	head frontMatter
	uri  string
	file string
}

func (g *Gateway) skillsFor(p access.Principal, grant access.Grant) []skill {
	var out []skill
	taken := map[string]bool{}
	for _, s := range harness.Eligible(g.c.Skills(), grant, p.Subjects()) {
		name := fileName(s.Name)
		if name == "" || taken[name] {
			name = s.ID
		}
		taken[name] = true
		out = append(out, asFile(s, name))
	}
	return out
}

var notInNameRe = regexp.MustCompile(`[^a-z0-9]+`)

// The extension takes small letters, digits and single hyphens.
func fileName(name string) string {
	name = strings.Trim(notInNameRe.ReplaceAllString(strings.ToLower(name), "-"), "-")
	return strings.TrimRight(name[:min(len(name), maxSkillName)], "-")
}

func asFile(s harness.Skill, name string) skill {
	head := frontMatter{Name: name, Description: cmp.Or(s.Description, s.Name)}
	top, err := yaml.Marshal(head)
	if err != nil {
		top = fmt.Appendf(nil, "name: %s\ndescription: %q\n", head.Name, head.Description)
	}
	return skill{Skill: s, head: head, uri: "skill://" + name + "/SKILL.md", file: "---\n" + string(top) + "---\n\n" + s.Body + "\n"}
}

func (g *Gateway) skillTool() tool {
	return tool{
		source: sourceSkills,
		Tool: toolcall.Tool{
			Name: "read_skill",
			Description: "Read one of the organization's skills: written instructions for a kind of work, such as its conventions for tickets, pull requests or incidents. " +
				"Leave the name out for the list of skills with what each is for, and read the one that fits before you start.",
			Schema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"The skill to read, by its name in the list. Leave it out for the list."}}}`),
		},
		run: func(ctx context.Context, p access.Principal, args json.RawMessage, _ map[string]json.RawMessage) answer {
			var in struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(args, &in) != nil {
				return failure("Pass the skill's name as text.")
			}
			skills := g.skillsFor(p, g.c.Access.Grant(ctx, p))
			if strings.TrimSpace(in.Name) == "" {
				return answer{Text: listOf(skills)}
			}
			name := fileName(in.Name)
			i := slices.IndexFunc(skills, func(s skill) bool { return s.head.Name == name || s.ID == strings.TrimSpace(in.Name) })
			if i < 0 {
				return failure("There is no such skill. " + listOf(skills))
			}
			return answer{Text: skills[i].file}
		},
	}
}

func listOf(skills []skill) string {
	if len(skills) == 0 {
		return "No skill is offered to you."
	}
	var b strings.Builder
	b.WriteString("The skills, each read by its name:")
	for _, s := range skills {
		b.WriteString("\n- " + s.head.Name + ": " + s.head.Description)
	}
	return b.String()
}

type skillFile struct {
	URI    string `json:"uri"`
	Digest string `json:"digest"`
	Size   int    `json:"size"`
}

type skillEntry struct {
	URI         string      `json:"uri"`
	Frontmatter frontMatter `json:"frontmatter"`
	Resources   []skillFile `json:"resources"`
}

func (s skill) entry() skillEntry {
	sum := sha256.Sum256([]byte(s.file))
	return skillEntry{URI: s.uri, Frontmatter: s.head, Resources: []skillFile{{URI: s.uri, Digest: "sha256:" + hex.EncodeToString(sum[:]), Size: len(s.file)}}}
}

type skillsParams struct {
	mcp.ParamsBase
	URI string `json:"uri"`
}

type skillsResult struct {
	mcp.ResultBase
	mcp.Cacheable
	ResultType string       `json:"resultType"`
	Skills     []skillEntry `json:"skills"`
}

type skillResult struct {
	mcp.ResultBase
	mcp.Cacheable
	ResultType string     `json:"resultType"`
	Skill      skillEntry `json:"skill"`
}

const complete = "complete"

func (g *Gateway) addSkills(s *mcp.Server, c caller, skills []skill) error {
	entries := make([]skillEntry, len(skills))
	for i, sk := range skills {
		entries[i] = sk.entry()
		s.AddResource(&mcp.Resource{URI: sk.uri, Name: sk.head.Name, Title: sk.Name, Description: sk.head.Description, MIMEType: skillMIME, Size: int64(len(sk.file))},
			func(ctx context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
				args, err := json.Marshal(map[string]string{"name": sk.head.Name})
				if err != nil {
					return nil, err
				}
				read := g.call(ctx, c, g.skillTool(), args)
				if read.Failed {
					return nil, mcp.ResourceNotFoundError(sk.uri)
				}
				return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: sk.uri, MIMEType: skillMIME, Text: read.Text}}}, nil
			})
	}
	err := mcp.AddReceivingCustomMethod(s, methodSkills, func(context.Context, *mcp.ServerSession, *skillsParams) (*skillsResult, error) {
		return &skillsResult{Cacheable: ofPerson, ResultType: complete, Skills: entries}, nil
	})
	if err != nil {
		return err
	}
	return mcp.AddReceivingCustomMethod(s, methodSkill, func(_ context.Context, _ *mcp.ServerSession, p *skillsParams) (*skillResult, error) {
		i := slices.IndexFunc(entries, func(e skillEntry) bool { return p != nil && e.URI == p.URI })
		if i < 0 {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "no such skill"}
		}
		return &skillResult{Cacheable: ofPerson, ResultType: complete, Skill: entries[i]}, nil
	})
}
