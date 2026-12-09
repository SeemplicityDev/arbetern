package llm

import (
	"regexp"
	"strconv"
	"strings"
)

// ModelLabel is a provider-neutral model name, accepted wherever a model ID is.
type ModelLabel string

const (
	ModelFable  ModelLabel = "fable"
	ModelOpus   ModelLabel = "opus"
	ModelSonnet ModelLabel = "sonnet"
	ModelHaiku  ModelLabel = "haiku"
)

var modelIDs = map[ModelLabel]string{
	ModelFable:  "claude-fable-5-2",
	ModelOpus:   "claude-opus-5-5",
	ModelSonnet: "claude-sonnet-5-5",
	ModelHaiku:  "claude-haiku-5-5",
}

// Model IDs name their family and version either as claude-<family>-<major>[-<minor>] or, before the 4 series, as claude-<major>[-<minor>]-<family>.
var (
	familyFirstRe  = regexp.MustCompile(`^claude-(fable|opus|sonnet|haiku)-(\d+)(?:-(\d{1,2}))?(?:$|[-@:\[])`)
	versionFirstRe = regexp.MustCompile(`^claude-(\d+)(?:-(\d{1,2}))?-(fable|opus|sonnet|haiku)(?:$|[-@:\[])`)
	// optionSuffixRe matches an option suffix such as "[1m]", kept when the ID before it is upgraded.
	optionSuffixRe = regexp.MustCompile(`\[[^\]]*\]$`)
)

// familyVersion reads a Claude model ID's family label and version, ignoring another provider's prefix.
func familyVersion(id string) (ModelLabel, int, bool) {
	id = bareModelID(strings.ToLower(strings.TrimSpace(id)))
	family, major, minor := "", "", ""
	if m := familyFirstRe.FindStringSubmatch(id); m != nil {
		family, major, minor = m[1], m[2], m[3]
	} else if m := versionFirstRe.FindStringSubmatch(id); m != nil {
		family, major, minor = m[3], m[1], m[2]
	} else {
		return "", 0, false
	}
	maj, _ := strconv.Atoi(major)
	mnr, _ := strconv.Atoi(minor)
	return ModelLabel(family), maj*100 + mnr, true
}

// superseded returns the label whose current model replaces id: an older release of the same family.
func superseded(id string) ModelLabel {
	label, version, ok := familyVersion(id)
	if !ok {
		return ""
	}
	_, current, ok := familyVersion(modelIDs[label])
	if !ok || version >= current {
		return ""
	}
	return label
}

// AnthropicModel resolves a model label or ID to its Anthropic API ID; an older release of a family resolves to the family's current model.
func AnthropicModel(model string) string {
	name := strings.TrimSpace(model)
	key := strings.ToLower(name)
	if id, ok := modelIDs[ModelLabel(key)]; ok {
		return id
	}
	if label := superseded(key); label != "" {
		return modelIDs[label] + optionSuffixRe.FindString(name)
	}
	if bare := bareModelID(key); bare != key {
		for _, id := range modelIDs {
			if id == bare {
				return id
			}
		}
	}
	return name
}

// KnownModel reports whether model is a label arbetern maps or a Claude model ID, bare or in a provider's form.
func KnownModel(model string) bool {
	key := strings.ToLower(strings.TrimSpace(model))
	if _, ok := modelIDs[ModelLabel(key)]; ok {
		return true
	}
	return strings.HasPrefix(bareModelID(key), "claude-")
}

// bareModelID strips the prefix a provider puts before a model ID: "<region>.anthropic." on Bedrock,
// "<catalog>.<schema>." or "databricks-" on Databricks.
func bareModelID(id string) string {
	if _, after, ok := strings.Cut(id, "anthropic."); ok {
		return after
	}
	if i := strings.Index(id, "claude-"); i > 0 && (strings.HasSuffix(id[:i], ".") || id[:i] == "databricks-") {
		return id[i:]
	}
	return id
}
