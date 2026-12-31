package llm

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	claudeFamily = "claude"
	// stampDigits is the length from which a number in a model name is a date or a build, not a version.
	stampDigits = 4
)

var (
	// claudeLabels are short names of Claude families, accepted wherever a model is named.
	claudeLabels = []string{"fable", "opus", "sonnet", "haiku"}
	// optionSuffixRe matches an option suffix such as "[1m]".
	optionSuffixRe  = regexp.MustCompile(`\[[^\]]*\]$`)
	lettersDigitsRe = regexp.MustCompile(`^([a-z]+)(\d+)$`)
)

// release is what a model name says about itself. Its family is the name without its numbers, so releases of one
// family differ only in version: "claude-opus" for "claude-opus-5-6", "gpt-astra" for "gpt-6-3-astra".
type release struct {
	family string
	// prefixed marks a name written in a provider's own form, which is called exactly as written.
	prefixed bool
	version  []int
	// stamp holds the numbers from a date or build on, which tell snapshots of one version apart.
	stamp []int
	// shown are the name's parts as people read them: "Claude", "Opus", "5.6".
	shown []string
}

func readName(name string) release {
	written := strings.ToLower(strings.TrimSpace(name))
	id := bareModelID(written)
	r := release{prefixed: id != written}
	id = optionSuffixRe.ReplaceAllString(id, "")
	if slices.Contains(claudeLabels, id) {
		id = claudeFamily + "-" + id
	}
	var words []string
	numbered := false
	for i, part := range strings.FieldsFunc(id, func(c rune) bool { return !isLetter(c) && !isDigit(c) }) {
		m := lettersDigitsRe.FindStringSubmatch(part)
		switch {
		case part == "latest":
			continue
		case m == nil && strings.TrimFunc(part, isDigit) == "", m != nil && len(m[1]) == 1 && i > 0:
			// "k3" and "v4" are numbers with a letter in front.
			digits := part
			if m != nil {
				digits = m[2]
			}
			switch {
			case !r.count(digits):
			case numbered:
				r.shown[len(r.shown)-1] += "." + digits
			default:
				r.shown = append(r.shown, strings.ToUpper(part))
			}
			numbered = true
			continue
		case m != nil:
			words = append(words, m[1])
			r.count(m[2])
		default:
			words = append(words, part)
		}
		r.shown = append(r.shown, titled(part))
		numbered = false
	}
	r.family = strings.Join(words, "-")
	return r
}

// count files a number under the version; from the first number long enough to be a date or a build, under the stamp.
func (r *release) count(digits string) (versioned bool) {
	n, _ := strconv.Atoi(digits)
	if len(r.stamp) > 0 || len(digits) >= stampDigits {
		r.stamp = append(r.stamp, n)
		return false
	}
	r.version = append(r.version, n)
	return true
}

// floats reports whether the name is a family's, which runs on the family's newest release.
func (r release) floats() bool {
	return r.family != "" && !r.prefixed && len(r.version) == 0 && len(r.stamp) == 0
}

func (r release) claude() bool {
	return r.family == claudeFamily || strings.HasPrefix(r.family, claudeFamily+"-")
}

// compare orders two releases of a family, the later one last. Of two snapshots of a version the undated name is the later: it follows them.
func (r release) compare(o release) int {
	undated := func(x release) int {
		if len(x.stamp) == 0 {
			return 1
		}
		return 0
	}
	return cmp.Or(slices.Compare(r.version, o.version), cmp.Compare(undated(r), undated(o)), slices.Compare(r.stamp, o.stamp))
}

// Family is the family of a model name in any provider's form: "claude-opus" for "opus", "claude-opus-5-6" and "system.ai.claude-opus-5-5".
func Family(name string) string { return readName(name).family }

// IsClaude reports whether a name is a Claude model's or a Claude family's.
func IsClaude(name string) bool { return readName(name).claude() }

func displayName(id string) string { return strings.Join(readName(id).shown, " ") }

// titled writes a part of a model name as people do; leading letters without a vowel are an acronym.
func titled(part string) string {
	letters := len(part) - len(strings.TrimLeftFunc(part, isLetter))
	if letters == 0 {
		return part
	}
	if !strings.ContainsAny(part[:letters], "aeiouy") {
		return strings.ToUpper(part[:letters]) + part[letters:]
	}
	return strings.ToUpper(part[:1]) + part[1:]
}

func isLetter(c rune) bool { return c >= 'a' && c <= 'z' }
func isDigit(c rune) bool  { return c >= '0' && c <= '9' }

// bareModelID strips what a provider puts before a model ID: "<region>.anthropic." on Bedrock,
// "<catalog>.<schema>." or "databricks-" on Databricks. A dot inside a version, as in "gpt-4.1", stays.
func bareModelID(id string) string {
	for i := len(id) - 2; i >= 0; i-- {
		if id[i] == '.' && isLetter(rune(id[i+1])) {
			id = id[i+1:]
			break
		}
	}
	return strings.TrimPrefix(id, databricksEndpointPrefix)
}

// BareID is a model ID without what a provider puts before it.
func BareID(id string) string { return bareModelID(strings.TrimSpace(id)) }

// sameModel reports whether two names are one model's, whatever provider's form each is in.
func sameModel(a, b string) bool {
	bare := func(s string) string { return bareModelID(strings.ToLower(strings.TrimSpace(s))) }
	return bare(a) == bare(b)
}
