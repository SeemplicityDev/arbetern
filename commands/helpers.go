package commands

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/justmike1/arbetern/integrations/github"
	"github.com/justmike1/arbetern/integrations/slack"
	"github.com/justmike1/arbetern/internal/httpx"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/origin"
	"github.com/justmike1/arbetern/internal/provenance"
	"github.com/justmike1/arbetern/internal/text"
)

// stripWhitespace removes every whitespace character from s so two strings
// that differ only in whitespace (trailing newline, blank lines, indentation)
// compare equal. Used to detect no-op / whitespace-only code edits.
func stripWhitespace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case ' ', '\t', '\n', '\r', '\v', '\f':
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func parseSlackBlocks(raw json.RawMessage) ([]json.RawMessage, error) {
	var encoded string
	if json.Unmarshal(raw, &encoded) == nil {
		raw = json.RawMessage(encoded)
	}
	if s := strings.TrimSpace(string(raw)); s == "" || s == "null" {
		return nil, nil
	}
	var blocks []json.RawMessage
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return nil, fmt.Errorf("'blocks' must be a JSON array of Block Kit blocks: %v", err)
	}
	return blocks, nil
}

func (h *GeneralHandler) mark(userID string) provenance.Mark {
	m := provenance.Mark{Source: h.source(), SessionID: h.sessionID, Console: h.appURL}
	switch m.Source {
	case origin.Workflow, origin.Dashboard:
		m.Label, m.WorkflowID, m.WorkflowName = h.itemLabel, h.workflowID, h.workflowName
		return m
	case origin.Project:
		m.ProjectID, m.ProjectName, m.TaskID = h.workflowID, h.workflowName, h.taskID
		return m
	}
	if userID = strings.TrimSpace(userID); slack.IsUserID(userID) {
		m.UserID = userID
	}
	m.UserName = cmp.Or(h.requesterName, h.slackUserName(userID))
	return m
}

func (h *GeneralHandler) repoMark(ctx context.Context, owner, repo, userID string) provenance.Mark {
	return h.ghClient.MarkFor(ctx, owner, repo, h.mark(userID))
}

func (h *GeneralHandler) prBody(ctx context.Context, owner, repo, userID, supplied, fallback string) string {
	return github.Sign(cmp.Or(strings.TrimSpace(supplied), fallback), h.repoMark(ctx, owner, repo, userID))
}

// requireDescription rejects a write-tool call that arrived with a blank
// description. description becomes the commit message, the PR title (when
// pr_title is absent), and part of the default PR body — so an empty one ships
// a real diff behind an untitled PR with a body that stops at
// "Change:". Every write tool declares it required, but a provider does not
// schema-check a tool_use block that was cut off at the output ceiling, so the
// argument can still arrive empty. Returns "" when the description is usable.
func requireDescription(description string) string {
	if strings.TrimSpace(description) == "" {
		return "Error: `description` is required and arrived empty, so nothing was committed and no pull request was opened. " +
			"Re-issue the call with a short description of the change (it becomes the commit message and the PR title), and pass pr_body for the reviewer-facing context."
	}
	return ""
}

// flexInt is an int that also unmarshals from a JSON string ("500") or a
// whole-valued float (500.0). Models routinely quote an integer-typed tool
// argument, and failing the whole call over the quoting costs a round-trip.
type flexInt int

func (f *flexInt) UnmarshalJSON(data []byte) error {
	s := strings.Trim(strings.TrimSpace(string(data)), `"`)
	if s == "" || s == "null" {
		return nil // absent / explicit null — leave the zero value for the caller's default
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("expected an integer, got %s", string(data))
	}
	*f = flexInt(n)
	return nil
}

// parseToolArgs unmarshals a JSON string into the target struct.
// Returns a user-facing error string if parsing fails.
func parseToolArgs[T any](argsJSON string) (T, string) {
	var args T
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return args, fmt.Sprintf("Error parsing arguments: %v", err)
	}
	return args, ""
}

// requireReady checks that an OAuthClient is non-nil and ready.
// Returns a user-facing error string if the client is not available.
//
// The two failures are reported differently on purpose. A missing client is a
// deployment fact that no amount of waiting fixes, and saying "may still be
// initializing" there sends the model into a retry loop and puts a misleading
// line in whatever channel it reports to.
func requireReady(name string, c OAuthClient) string {
	if isNilClient(c) {
		return fmt.Sprintf("Error: %s is not configured in this deployment, so the call was not attempted. Retrying will not help; report it as a configuration gap.", name)
	}
	if !c.Ready() {
		return fmt.Sprintf("Error: %s integration is not connected. It may still be initializing — please try again shortly.", name)
	}
	return ""
}

// isNilClient reports whether c is unset, treating a typed-nil pointer as nil.
// An unconfigured integration arrives as a non-nil interface holding a nil pointer, which `c == nil` does not catch.
func isNilClient(c OAuthClient) bool {
	if c == nil {
		return true
	}
	switch v := reflect.ValueOf(c); v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return v.IsNil()
	default:
		return false
	}
}

// integrationToolErr logs a failed integration call with the API's own diagnostic and returns the message the model may see.
func integrationToolErr(integration, action, userID, channelID string, err error) string {
	detail := err.Error()
	var d interface{ Detail() string }
	if errors.As(err, &d) {
		detail = d.Detail()
	}
	callLogger(userID, channelID).Error("an integration call failed", logs.IntegrationAttr(integration), logs.OperationAttr(action), logs.DetailAttr(detail))
	return fmt.Sprintf("Error %s: %v", action, err)
}

// Integration names, as the access policy and the tool catalogue spell them.
const (
	integrationNVD         = "nvd"
	integrationPyPI        = "pypi"
	integrationSalesforce  = "salesforce"
	integrationChorus      = "chorus"
	integrationAtlassian   = "atlassian" // Jira + Confluence (shared client).
	integrationDatadog     = "datadog"
	integrationAWS         = "aws"
	integrationDatabricks  = "databricks"
	integrationClickHouse  = "clickhouse"
	integrationFreshworks  = "freshworks"
	integrationGoogle      = "google" // Google Drive + Sheets (shared service-account client).
	integrationDocument360 = "document360"
	integrationGrafana     = "grafana"
	integrationFigma       = "figma"
	integrationPostgres    = "postgres"
	integrationGitHub      = "github"
	integrationSlack       = "slack"
	integrationAzure       = "azure"

	integrationPostgresLookup     = "postgres-lookup"
	integrationPostgresConfig     = "postgres-config"
	integrationClickHouseLookup   = "clickhouse-lookup"
	integrationClickHouseDiagnose = "clickhouse-diagnose"
	integrationDatabricksData     = "databricks-data"
)

type capability struct {
	family string
	label  string
}

// Capabilities are separately granted reads over an integration's client; each inherits its family's sensitive flag.
var capabilities = map[string]capability{
	integrationPostgresLookup:     {integrationPostgres, "PostgreSQL lookups by id"},
	integrationPostgresConfig:     {integrationPostgres, "PostgreSQL configuration rows"},
	integrationClickHouseLookup:   {integrationClickHouse, "ClickHouse lookups by id"},
	integrationClickHouseDiagnose: {integrationClickHouse, "ClickHouse slow queries and estimates"},
	integrationDatabricksData:     {integrationDatabricks, "Databricks schema and aggregates"},
}

// IntegrationFamily returns the integration a capability belongs to, or id itself.
func IntegrationFamily(id string) string {
	if c, ok := capabilities[id]; ok {
		return c.family
	}
	return id
}

// CapabilityLabels names each capability integration for the console.
func CapabilityLabels() map[string]string {
	out := make(map[string]string, len(capabilities))
	for id, c := range capabilities {
		out[id] = c.label
	}
	return out
}

// ToolsForIntegration returns the sorted names of the tools the console lists under an integration and its capabilities.
func ToolsForIntegration(integration string) []string {
	var names []string
	for tool, integ := range toolIntegration {
		if integ == integration || IntegrationFamily(integ) == integration {
			names = append(names, tool)
		}
	}
	sort.Strings(names)
	return names
}

// generatedBranchRE matches branches from github.GenerateBranchName; a model copies them into `branch`, so they are refused as a base.
var generatedBranchRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*/patch-[0-9]+$`)

// resolveRepoBranch resolves the GitHub owner and fills in the default branch
// when branch is empty. It also silently replaces obviously-wrong bases
// (auto-generated <prefix>/patch-<ts> head branches) with the repo default so a
// confused LLM cannot open a PR that targets a stale branch of an earlier run.
func resolveRepoBranch(ctx context.Context, ghClient *github.Client, repo, branch string) (owner, resolvedBranch string, errMsg string) {
	owner, err := ghClient.ResolveOwner(ctx)
	if err != nil {
		return "", "", fmt.Sprintf("Error resolving owner: %v", err)
	}
	if branch != "" && generatedBranchRE.MatchString(branch) {
		logger.Info("an auto-generated branch is ignored as a base, falling back to the default branch", logs.RepoAttr(owner, repo), logs.BranchAttr(branch))
		branch = ""
	}
	if branch == "" {
		branch, err = ghClient.GetDefaultBranch(ctx, owner, repo)
		if err != nil {
			return "", "", fmt.Sprintf("Error getting default branch: %v", err)
		}
	}
	return owner, branch, ""
}

// A merged or closed PR is refused rather than reopened: its branch may be gone, and new work on a finished review belongs in its own PR.
func resolveWriteBranch(ctx context.Context, ghClient *github.Client, owner, repo, branchName string, prNumber int, prURL string) (branch string, errMsg string) {
	if strings.TrimSpace(prURL) != "" {
		prOwner, prRepo, prNum, err := github.ParsePRURL(prURL)
		if err != nil {
			return "", fmt.Sprintf("Error parsing pr_url: %v", err)
		}
		if !strings.EqualFold(prOwner, owner) || !strings.EqualFold(prRepo, repo) {
			return "", fmt.Sprintf("Error: pr_url points at %s/%s but this change targets %s/%s. Pass the pull request that belongs to the repo you are changing.", prOwner, prRepo, owner, repo)
		}
		prNumber = prNum
	}
	if prNumber <= 0 {
		return branchName, ""
	}

	pr, err := ghClient.GetPullRequestRefs(ctx, owner, repo, prNumber)
	if err != nil {
		return "", fmt.Sprintf("Error reading pull request #%d: %v", prNumber, err)
	}
	if pr.State != github.PRStateOpen {
		return "", fmt.Sprintf("Error: PR #%d in %s/%s is %s, so changes cannot be added to it. Open a new pull request instead (omit pr_number and pr_url).",
			prNumber, owner, repo, github.PRStateLabel(pr))
	}
	if pr.HeadRef == "" {
		return "", fmt.Sprintf("Error: PR #%d in %s/%s reports no head branch, so the change cannot be committed to it.", prNumber, owner, repo)
	}
	if pr.HeadRepo != "" && !strings.EqualFold(pr.HeadRepo, owner+"/"+repo) {
		return "", fmt.Sprintf("Error: PR #%d in %s/%s comes from %s, so its branch cannot be written to. Drop pr_number and pr_url to open a pull request of your own.", prNumber, owner, repo, pr.HeadRepo)
	}
	if requested := strings.TrimSpace(branchName); requested != "" && requested != pr.HeadRef {
		return "", fmt.Sprintf("Error: branch_name %q conflicts with PR #%d, whose head branch is %q. Pass only one of them.", requested, prNumber, pr.HeadRef)
	}
	return pr.HeadRef, ""
}

func (h *GeneralHandler) writeTarget(ctx context.Context, owner, repo, base, branchName string, prNumber int, prURL string) (WriteTarget, string) {
	requested, errMsg := resolveWriteBranch(ctx, h.ghClient, owner, repo, branchName, prNumber, prURL)
	if errMsg != "" {
		return WriteTarget{}, errMsg
	}
	t, err := h.branchMgr.Target(ctx, owner, repo, base, requested)
	if err != nil {
		return WriteTarget{}, fmt.Sprintf("Error: %v", err)
	}
	return t, ""
}

func intoNote(r *CommitResult) string {
	if r.Into == "" {
		return ""
	}
	return fmt.Sprintf(" It merges into %s: that branch was not created in this conversation, so the change was not committed onto it.", r.Into)
}

const (
	maxPRLabels     = 10
	maxListedLabels = 50
)

func resolvePRLabels(ctx context.Context, gh *github.Client, owner, repo string, labels []string) ([]string, error) {
	switch {
	case len(labels) == 0:
		return nil, nil
	case len(labels) > maxPRLabels:
		return nil, fmt.Errorf("%d labels are more than the %d a pull request may get, so nothing was written", len(labels), maxPRLabels)
	}
	have, err := gh.RepoLabels(ctx, owner, repo)
	if err != nil {
		return nil, err
	}
	found, missing := github.MatchLabels(have, labels)
	switch len(missing) {
	case 0:
		return found, nil
	case 1:
		return nil, fmt.Errorf("%s/%s has no label %s and arbetern never creates labels, so nothing was written. Pass only labels it has; %s", owner, repo, quoteLabels(missing), labelChoices(have))
	default:
		return nil, fmt.Errorf("%s/%s has no labels %s and arbetern never creates labels, so nothing was written. Pass only labels it has; %s", owner, repo, quoteLabels(missing), labelChoices(have))
	}
}

func labelChoices(have []string) string {
	if len(have) == 0 {
		return "it has no labels at all"
	}
	sorted := slices.SortedFunc(slices.Values(have), func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	if len(sorted) > maxListedLabels {
		return fmt.Sprintf("its labels include %s and %d more", quoteLabels(sorted[:maxListedLabels]), len(sorted)-maxListedLabels)
	}
	return "its labels are " + quoteLabels(sorted)
}

func quoteLabels(labels []string) string {
	quoted := make([]string, len(labels))
	for i, l := range labels {
		quoted[i] = strconv.Quote(l)
	}
	return strings.Join(quoted, ", ")
}

func labelPR(ctx context.Context, gh *github.Client, prURL string, labels []string) error {
	if len(labels) == 0 {
		return nil
	}
	owner, repo, number, err := github.ParsePRURL(prURL)
	if err == nil {
		err = gh.AddLabels(ctx, owner, repo, number, labels)
	}
	if err != nil {
		logger.Warn("a pull request could not be labelled", logs.URLAttr(prURL), logs.LabelsAttr(labels), logs.ErrAttr(err))
	}
	return err
}

func labelNote(err error) string {
	if err == nil {
		return ""
	}
	return fmt.Sprintf(" It opened without its labels: %v.", err)
}

// httpGetClient is shared by http_get. Its transport resolves each hostname
// and refuses any address that is not publicly routable, so a name that points
// at a cluster service or the instance metadata endpoint fails at connect time
// rather than passing a hostname-only check.
var httpGetClient = httpx.SafeClient(25*time.Second, 5)

// validatePublicURL rejects non-http(s) schemes and obvious internal targets
// before the request is built. The dialer guard is what actually enforces the
// destination; this is the early, friendlier error.
func validatePublicURL(raw string) error { return httpx.ValidateURL(raw) }

// doHTTPGet implements the http_get tool. Errors are returned inline so
// the LLM can react and retry.
func doHTTPGet(ctx context.Context, rawURL, accept string, maxBytes int, userID, channelID string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "Error: url is required."
	}
	if err := validatePublicURL(rawURL); err != nil {
		return fmt.Sprintf("Error: %v", err)
	}
	if maxBytes <= 0 {
		maxBytes = 200_000
	}
	if maxBytes > 1_048_576 {
		maxBytes = 1_048_576
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return fmt.Sprintf("Error building request: %v", err)
	}
	req.Header.Set("User-Agent", "arbetern-http-get/1.0")
	if strings.TrimSpace(accept) == "" {
		accept = "application/json, application/yaml, text/yaml, text/plain, */*"
	}
	req.Header.Set("Accept", accept)

	resp, err := httpGetClient.Do(req)
	if err != nil {
		return fmt.Sprintf("Error fetching %s: %v", rawURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, rerr := io.ReadAll(io.LimitReader(resp.Body, int64(maxBytes)+1))
	if rerr != nil {
		return fmt.Sprintf("Error reading response from %s: %v", rawURL, rerr)
	}
	truncated := false
	if len(body) > maxBytes {
		body = []byte(text.TruncatePlain(string(body), maxBytes))
		truncated = true
	}
	callLogger(userID, channelID).Info("fetched a URL", logs.URLAttr(rawURL), logs.HTTPStatusAttr(resp.StatusCode), logs.BytesAttr(int64(len(body))), truncatedAttr(truncated))

	header := fmt.Sprintf("GET %s\nStatus: %d %s\nContent-Type: %s\nBody bytes: %d%s\n---\n",
		rawURL,
		resp.StatusCode, http.StatusText(resp.StatusCode),
		resp.Header.Get("Content-Type"),
		len(body),
		map[bool]string{true: " (truncated — re-request with a more specific URL or higher max_bytes if needed)", false: ""}[truncated],
	)
	return header + string(body)
}

// fileWindowContext is the number of lines added on either side of a requested
// line range. A ticket or stack trace names an approximate line, and the code
// that matters is the enclosing function — so a bare one-line request still
// returns something interpretable.
const fileWindowContext = 30

// maxFileWindowLines caps a single windowed read so a start_line=1,
// end_line=99999 request degrades into a large-but-bounded slice rather than
// re-dumping the whole file the window exists to avoid.
const maxFileWindowLines = 800

// sliceFileLines returns the 1-indexed, inclusive [start,end] line range of
// content, padded by fileWindowContext on each side and prefixed with line
// numbers. Out-of-range bounds are clamped rather than rejected: callers derive
// them from stack traces and ticket text, where the cited line is frequently
// stale by a few revisions, and a clamped window is far more useful than an
// error the caller reads as "the code is not there".
func sliceFileLines(path, content string, start, end int) string {
	lines := strings.Split(content, "\n")
	total := len(lines)

	if start <= 0 {
		start = 1
	}
	if end <= 0 || end < start {
		end = start
	}
	if start > total {
		return fmt.Sprintf("%s has %d lines; requested start_line %d is past the end of the file. "+
			"The line number is likely stale — re-read without start_line/end_line, or use search_code to find the symbol.",
			path, total, start)
	}

	from := max(1, start-fileWindowContext)
	to := min(total, end+fileWindowContext)
	if to-from+1 > maxFileWindowLines {
		to = from + maxFileWindowLines - 1
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "%s — lines %d-%d of %d (requested %d-%d, padded by %d lines of context):\n",
		path, from, to, total, start, end, fileWindowContext)
	for i := from; i <= to; i++ {
		fmt.Fprintf(&sb, "%6d\t%s\n", i, lines[i-1])
	}
	if to < total {
		fmt.Fprintf(&sb, "... (%d more lines below; request a later range to continue)\n", total-to)
	}
	return sb.String()
}

const (
	confluencePartChars    = 12000
	maxConfluencePartChars = 50000
)

func confluenceBodyPart(body string, offset, maxChars int) string {
	if maxChars <= 0 {
		maxChars = confluencePartChars
	}
	maxChars = min(maxChars, maxConfluencePartChars)
	chars := []rune(body)
	total := len(chars)
	offset = max(offset, 0)
	if offset == 0 && total <= maxChars {
		return body
	}
	if offset >= total {
		return fmt.Sprintf("(The body has %d characters, so nothing is left from offset_chars=%d.)", total, offset)
	}
	end := min(offset+maxChars, total)
	part := string(chars[offset:end])
	if end == total {
		return fmt.Sprintf("%s\n... (characters %d to %d of %d: the end of the page)", part, offset, end, total)
	}
	return fmt.Sprintf("%s\n... (characters %d to %d of %d; the page goes on: call again with offset_chars=%d)", part, offset, end, total, end)
}

// stateSuffix renders an optional PR-state filter for inclusion in a tool
// result, so the model can tell "nothing matched" from "nothing matched in
// this state" — the second is not evidence that no PR exists.
func stateSuffix(state string) string {
	if state == "" {
		return ""
	}
	return fmt.Sprintf(" (state: %s)", state)
}
