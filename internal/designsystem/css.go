package designsystem

import (
	"fmt"
	"strings"
)

type declaration struct{ Name, Value string }

type rule struct {
	Selectors    []string
	Declarations []declaration
}

func (r rule) value(name string) string {
	value := ""
	for _, d := range r.Declarations {
		if d.Name == name {
			value = d.Value
		}
	}
	return value
}

func (r rule) has(selector string) bool {
	for _, s := range r.Selectors {
		if s == selector {
			return true
		}
	}
	return false
}

func parseRules(src string) []rule {
	src = stripComments(src)
	var rules []rule
	for {
		open := strings.IndexByte(src, '{')
		if open < 0 {
			return rules
		}
		end := blockEnd(src, open)
		if end < 0 {
			return rules
		}
		prelude, body := src[:open], src[open+1:end]
		src = src[end+1:]
		// A block that holds further rules, such as @media, is left out.
		if strings.Contains(body, "{") {
			continue
		}
		if cut := strings.LastIndexByte(prelude, ';'); cut >= 0 {
			prelude = prelude[cut+1:]
		}
		parsed := rule{Selectors: splitOutside(prelude, ',')}
		for _, part := range splitOutside(body, ';') {
			name, value, found := strings.Cut(part, ":")
			if found {
				parsed.Declarations = append(parsed.Declarations, declaration{strings.TrimSpace(name), strings.TrimSpace(value)})
			}
		}
		rules = append(rules, parsed)
	}
}

func ruleFor(rules []rule, selector string) (rule, error) {
	for _, r := range rules {
		if r.has(selector) {
			return r, nil
		}
	}
	return rule{}, fmt.Errorf("no rule for %q", selector)
}

func stripComments(src string) string {
	var out strings.Builder
	for {
		open := strings.Index(src, "/*")
		if open < 0 {
			out.WriteString(src)
			return out.String()
		}
		out.WriteString(src[:open])
		end := strings.Index(src[open+2:], "*/")
		if end < 0 {
			return out.String()
		}
		src = src[open+2+end+2:]
	}
}

func blockEnd(src string, open int) int {
	depth, quote := 0, byte(0)
	for i := open; i < len(src); i++ {
		c := src[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func splitOutside(src string, sep byte) []string {
	var parts []string
	depth, quote, from := 0, byte(0), 0
	add := func(to int) {
		if part := strings.TrimSpace(src[from:to]); part != "" {
			parts = append(parts, strings.Join(strings.Fields(part), " "))
		}
		from = to + 1
	}
	for i := 0; i < len(src); i++ {
		c := src[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(' || c == '[':
			depth++
		case c == ')' || c == ']':
			depth--
		case c == sep && depth == 0:
			add(i)
		}
	}
	add(len(src))
	return parts
}
