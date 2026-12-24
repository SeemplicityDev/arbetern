package commands

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/justmike1/arbetern/integrations/github"
)

const (
	maxCommitChanges  = 100
	maxListedFiles    = 30
	commitReadsAtOnce = 8
)

type fileChangeArg struct {
	Path       string  `json:"path"`
	Content    *string `json:"content"`
	OldContent *string `json:"old_content"`
	NewContent *string `json:"new_content"`
	Delete     bool    `json:"delete"`
}

type pendingFile struct {
	path     string
	original string
	blob     string
	content  string
	exists   bool
}

func (h *GeneralHandler) commitFiles(ctx context.Context, channelID, userID, argsJSON string) string {
	args, errMsg := parseToolArgs[struct {
		Repo        string          `json:"repo"`
		Changes     []fileChangeArg `json:"changes"`
		Description string          `json:"description"`
		PRBody      string          `json:"pr_body"`
		PRTitle     string          `json:"pr_title"`
		Labels      []string        `json:"labels"`
		BranchName  string          `json:"branch_name"`
		PRNumber    int             `json:"pr_number"`
		PRURL       string          `json:"pr_url"`
		Branch      string          `json:"branch"`
	}](argsJSON)
	if errMsg != "" {
		return errMsg
	}
	if errMsg := requireDescription(args.Description); errMsg != "" {
		return errMsg
	}
	switch n := len(args.Changes); {
	case n == 0:
		return "Error: changes is empty. List every file of the change: new files with content, edits with old_content and new_content, deletions with delete: true."
	case n > maxCommitChanges:
		return fmt.Sprintf("Error: %d changes are more than the %d one commit takes. Split the work into logical changes of at most %d files each.", n, maxCommitChanges, maxCommitChanges)
	}
	owner, baseBranch, errMsg := resolveRepoBranch(ctx, h.ghClient, args.Repo, args.Branch)
	if errMsg != "" {
		return errMsg
	}
	target, errMsg := h.writeTarget(ctx, owner, args.Repo, baseBranch, args.BranchName, args.PRNumber, args.PRURL)
	if errMsg != "" {
		return errMsg
	}
	files, errMsg := h.applyChanges(ctx, owner, args.Repo, target.ReadFrom(), args.Changes)
	if errMsg != "" {
		return errMsg
	}
	changes, errMsg := commitChanges(files)
	if errMsg != "" {
		return errMsg
	}
	paths := make([]string, len(changes))
	for i, ch := range changes {
		paths[i] = ch.Path
	}

	userName := h.slackUserName(userID)
	prBody := h.buildPRBody(userID, userName, args.PRBody, fmt.Sprintf("Automated change requested via %s.\n\nChange: %s\n\n%s", h.attribution(userID, userName).Phrase(), args.Description, fileList(changes)))
	result, err := h.branchMgr.CommitAndPR(ctx, owner, args.Repo, target, args.Description, prBody, args.PRTitle, args.Labels, paths,
		func(branch string) error {
			return h.ghClient.CommitFiles(ctx, owner, args.Repo, branch, args.Description, changes)
		})
	if err != nil {
		if errors.Is(err, github.ErrFileChanged) {
			return fmt.Sprintf("Error: %v. Nothing was committed: read those files again and send the whole change again.", err)
		}
		return fmt.Sprintf("Error: %v", err)
	}
	log.Printf("[user=%s channel=%s] commit_files: %d files, PR %s (new=%t)", userID, channelID, len(changes), result.PrURL, result.IsNew)
	count := fmt.Sprintf("%d files", len(changes))
	if len(changes) == 1 {
		count = "1 file"
	}
	if result.IsNew {
		return fmt.Sprintf("Committed %s in one commit and opened pull request: %s", count, result.PrURL) + intoNote(result) + labelNote(result.LabelErr)
	}
	return fmt.Sprintf("Committed %s in one commit to existing PR: %s", count, result.PrURL)
}

func (h *GeneralHandler) applyChanges(ctx context.Context, owner, repo, ref string, changes []fileChangeArg) ([]*pendingFile, string) {
	byPath := map[string]*pendingFile{}
	var files []*pendingFile
	for i, ch := range changes {
		p, ok := changePath(ch.Path)
		if !ok {
			return nil, fmt.Sprintf("Error: change %d: path %q is not a file path inside the repository.", i+1, ch.Path)
		}
		if byPath[p] == nil {
			byPath[p] = &pendingFile{path: p}
			files = append(files, byPath[p])
		}
	}
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(commitReadsAtOnce)
	for _, f := range files {
		g.Go(func() error {
			content, blob, err := h.ghClient.GetFileContent(gctx, owner, repo, f.path, ref)
			switch {
			case err == nil:
				f.original, f.blob, f.content, f.exists = content, blob, content, true
			case !github.IsNotFound(err):
				return fmt.Errorf("reading %s: %w", f.path, err)
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, fmt.Sprintf("Error %v", err)
	}
	for i, ch := range changes {
		p, _ := changePath(ch.Path)
		if problem := byPath[p].apply(ch); problem != "" {
			return nil, fmt.Sprintf("Error: change %d (%s): %s Nothing was committed.", i+1, p, problem)
		}
	}
	return files, ""
}

func changePath(p string) (string, bool) {
	p = strings.Trim(strings.TrimSpace(p), "/")
	if p == "" || p == "." || p == ".." || strings.HasPrefix(p, "../") || path.Clean(p) != p {
		return "", false
	}
	return p, true
}

func (f *pendingFile) apply(ch fileChangeArg) string {
	create := ch.Content != nil
	edit := ch.OldContent != nil || ch.NewContent != nil
	switch {
	case create && !edit && !ch.Delete:
		if f.exists {
			return "the file already exists. Edit it with old_content and new_content instead."
		}
		f.content, f.exists = *ch.Content, true
	case edit && !create && !ch.Delete:
		if ch.OldContent == nil || ch.NewContent == nil || *ch.OldContent == "" {
			return "an edit needs both old_content, which must not be empty, and new_content."
		}
		if !f.exists {
			return "the file does not exist. Create it with content instead."
		}
		switch n := strings.Count(f.content, *ch.OldContent); n {
		case 0:
			return "old_content was not found. It must be an exact substring of the current file, including whitespace and indentation; read the file again."
		case 1:
			f.content = strings.Replace(f.content, *ch.OldContent, *ch.NewContent, 1)
		default:
			return fmt.Sprintf("old_content matches %d places. Include more surrounding lines so it matches once.", n)
		}
	case ch.Delete && !create && !edit:
		if !f.exists {
			return "the file does not exist, so it cannot be deleted."
		}
		f.content, f.exists = "", false
	default:
		return "give exactly one of: content (a new file), old_content with new_content (an edit), or delete: true."
	}
	return ""
}

func commitChanges(files []*pendingFile) ([]github.FileChange, string) {
	var out []github.FileChange
	whitespaceOnly := true
	for _, f := range files {
		switch {
		case f.blob == "" && !f.exists, f.blob != "" && f.exists && f.content == f.original:
			continue
		case !f.exists:
			out = append(out, github.FileChange{Path: f.path, Delete: true, Blob: f.blob})
		default:
			out = append(out, github.FileChange{Path: f.path, Content: f.content, Blob: f.blob})
		}
		if f.blob == "" || !f.exists || stripWhitespace(f.content) != stripWhitespace(f.original) {
			whitespaceOnly = false
		}
	}
	switch {
	case len(out) == 0:
		return nil, "Error: the changes leave every file as it was, so there is nothing to commit."
	case whitespaceOnly:
		return nil, "Error: the only effective change is whitespace (trailing newline / spaces / blank lines). This is rejected because it is not a real code change. Read the files again, then send a change with a substantive content difference."
	}
	return out, ""
}

func fileList(changes []github.FileChange) string {
	var b strings.Builder
	for i, ch := range changes {
		if i == maxListedFiles {
			fmt.Fprintf(&b, "- and %d more\n", len(changes)-i)
			break
		}
		action := "changed"
		switch {
		case ch.Delete:
			action = "deleted"
		case ch.Blob == "":
			action = "added"
		}
		fmt.Fprintf(&b, "- `%s` (%s)\n", ch.Path, action)
	}
	return strings.TrimRight(b.String(), "\n")
}
