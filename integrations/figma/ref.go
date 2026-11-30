package figma

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

var (
	keyRe    = regexp.MustCompile(`^[A-Za-z0-9]{6,128}$`)
	nodeIDRe = regexp.MustCompile(`^I?\d+:\d+(;\d+:\d+)*$`)
	numberRe = regexp.MustCompile(`^\d{1,32}$`)
)

// fileKinds are the link path segments a file key follows.
var fileKinds = map[string]bool{"file": true, "design": true, "proto": true, "board": true, "slides": true}

// FileRef names a file, or a branch of one, and the nodes a link points at.
type FileRef struct {
	Key     string
	NodeIDs []string
}

// ParseFile reads a Figma link or a bare file key.
func ParseFile(ref string) (FileRef, error) {
	ref = strings.TrimSpace(ref)
	u, ok := figmaURL(ref)
	if !ok {
		if keyRe.MatchString(ref) {
			return FileRef{Key: ref}, nil
		}
		return FileRef{}, fmt.Errorf("%q is neither a Figma link nor a file key", ref)
	}
	var out FileRef
	segs := pathSegments(u)
	for i := 0; i+1 < len(segs); i++ {
		if !fileKinds[segs[i]] {
			continue
		}
		out.Key = segs[i+1]
		if i+3 < len(segs) && segs[i+2] == "branch" {
			out.Key = segs[i+3]
		}
		break
	}
	if !keyRe.MatchString(out.Key) {
		return FileRef{}, fmt.Errorf("the link %q points at no Figma file", ref)
	}
	if id := u.Query().Get("node-id"); id != "" {
		node, err := ParseNodeID(id)
		if err != nil {
			return FileRef{}, err
		}
		out.NodeIDs = []string{node}
	}
	return out, nil
}

// ParseNodeID accepts a node id as links write it (1-2) or as the API does (1:2).
func ParseNodeID(s string) (string, error) {
	id := strings.ReplaceAll(strings.TrimSpace(s), "-", ":")
	if !nodeIDRe.MatchString(id) {
		return "", fmt.Errorf("%q is not a Figma node id", s)
	}
	return id, nil
}

// ParseTeam reads a team link or a team id.
func ParseTeam(ref string) (string, error) { return parseNumbered(ref, "team") }

// ParseFolder reads a folder link, including one from before folders were called projects, or a folder id.
func ParseFolder(ref string) (string, error) { return parseNumbered(ref, "folder", "project") }

func parseNumbered(ref string, kinds ...string) (string, error) {
	ref = strings.TrimSpace(ref)
	if numberRe.MatchString(ref) {
		return ref, nil
	}
	if u, ok := figmaURL(ref); ok {
		segs := pathSegments(u)
		for i := 0; i+1 < len(segs); i++ {
			if slices.Contains(kinds, segs[i]) && numberRe.MatchString(segs[i+1]) {
				return segs[i+1], nil
			}
		}
	}
	return "", fmt.Errorf("%q is neither a Figma %s link nor a %s id", ref, kinds[0], kinds[0])
}

// Link returns the address of a file, or of a node in it, in the Figma app.
func Link(key, nodeID string) string {
	link := "https://www.figma.com/file/" + key
	if nodeID != "" {
		link += "?node-id=" + url.QueryEscape(strings.ReplaceAll(nodeID, ":", "-"))
	}
	return link
}

func figmaURL(s string) (*url.URL, bool) {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, false
	}
	host := strings.ToLower(u.Hostname())
	return u, host == "figma.com" || strings.HasSuffix(host, ".figma.com")
}

func pathSegments(u *url.URL) []string {
	return strings.Split(strings.Trim(u.Path, "/"), "/")
}
