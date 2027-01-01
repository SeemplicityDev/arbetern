package logs

import (
	"fmt"
	"log/slog"
	"time"
)

// The attributes more than one package logs: each key is written here and nowhere else, so it means one thing everywhere.

// ComponentAttr names the part of arbetern an event comes from.
func ComponentAttr(name string) slog.Attr { return slog.String("component", name) }

// ErrAttr carries the error an event is about; a nil error adds nothing.
func ErrAttr(err error) slog.Attr {
	if err == nil {
		return slog.Attr{}
	}
	return slog.String("error", err.Error())
}

// ReasonAttr says why something was refused, skipped or ended.
func ReasonAttr(reason string) slog.Attr { return slog.String("reason", reason) }

// DetailAttr carries what a third party said about an event, in its own words; an empty detail adds nothing.
func DetailAttr(detail string) slog.Attr {
	if detail == "" {
		return slog.Attr{}
	}
	return slog.String("detail", detail)
}

// DurationAttr is how long something took.
func DurationAttr(d time.Duration) slog.Attr { return slog.Duration("duration", d) }

// CountAttr is how many things an event covers.
func CountAttr(n int) slog.Attr { return slog.Int("count", n) }

// AttemptAttr is which try of a repeated call an event belongs to, counted from one.
func AttemptAttr(n int) slog.Attr { return slog.Int("attempt", n) }

// UserAttr is the person an event ran for, by their Slack user id.
func UserAttr(id string) slog.Attr { return slog.String("user", id) }

// PrincipalAttr is who an access decision was about: a person, a service principal or an API key.
func PrincipalAttr(id string) slog.Attr { return slog.String("principal", id) }

// ChannelAttr is a Slack channel id.
func ChannelAttr(id string) slog.Attr { return slog.String("channel", id) }

// ThreadAttr is the timestamp that names a Slack thread.
func ThreadAttr(ts string) slog.Attr { return slog.String("thread", ts) }

// SessionAttr is a session id.
func SessionAttr(id string) slog.Attr { return slog.String("session", id) }

// TurnAttr is the key of one request within a session; an event outside a request adds nothing.
func TurnAttr(key string) slog.Attr {
	if key == "" {
		return slog.Attr{}
	}
	return slog.String("turn", key)
}

// ToolAttr is the name of a tool a session called.
func ToolAttr(name string) slog.Attr { return slog.String("tool", name) }

// IntegrationAttr is the access-policy id of an integration.
func IntegrationAttr(id string) slog.Attr { return slog.String("integration", id) }

// ConnectorAttr is the id of an MCP connector.
func ConnectorAttr(id string) slog.Attr { return slog.String("connector", id) }

// SkillAttr is the id of a skill.
func SkillAttr(id string) slog.Attr { return slog.String("skill", id) }

// ModelAttr is the id of a model.
func ModelAttr(id string) slog.Attr { return slog.String("model", id) }

// ReadTokensAttr is how many prompt tokens a model read afresh, not from its prompt cache.
func ReadTokensAttr[N int | int64](n N) slog.Attr { return slog.Int64("read_tokens", int64(n)) }

// CachedTokensAttr is how many prompt tokens a model read from its prompt cache.
func CachedTokensAttr[N int | int64](n N) slog.Attr { return slog.Int64("cached_tokens", int64(n)) }

// OutputTokensAttr is how many tokens a model wrote.
func OutputTokensAttr[N int | int64](n N) slog.Attr { return slog.Int64("output_tokens", int64(n)) }

// RepoAttr is a repository as owner/name; an empty owner leaves the name alone.
func RepoAttr(owner, name string) slog.Attr {
	if owner == "" {
		return slog.String("repo", name)
	}
	return slog.String("repo", owner+"/"+name)
}

// BranchAttr is a git branch.
func BranchAttr(name string) slog.Attr { return slog.String("branch", name) }

// PullRequestAttr is the number of a pull request in its repository.
func PullRequestAttr(number int) slog.Attr { return slog.Int("pull_request", number) }

// ProjectAttr is the id of a project.
func ProjectAttr(id string) slog.Attr { return slog.String("project", id) }

// TaskAttr is the id of a project's task.
func TaskAttr(id string) slog.Attr { return slog.String("task", id) }

// WorkflowAttr is a workflow as label/id; an empty label leaves the id alone.
func WorkflowAttr(label, id string) slog.Attr { return slog.String("workflow", labelled(label, id)) }

// DashboardAttr is a dashboard as label/id; an empty label leaves the id alone.
func DashboardAttr(label, id string) slog.Attr { return slog.String("dashboard", labelled(label, id)) }

func labelled(label, id string) string {
	if label == "" {
		return id
	}
	return label + "/" + id
}

// TicketAttr is the key of a ticket in the tracker it lives in.
func TicketAttr(key string) slog.Attr { return slog.String("ticket", key) }

// ObjectAttr is the key of an object in the state bucket.
func ObjectAttr(key string) slog.Attr { return slog.String("object", key) }

// PathAttr is a file path or the path of a request.
func PathAttr(path string) slog.Attr { return slog.String("path", path) }

// URLAttr is an address arbetern called or was given.
func URLAttr(url string) slog.Attr { return slog.String("url", url) }

// TargetAttr is the host, with its port when it has one, that a connection goes to.
func TargetAttr(hostport string) slog.Attr { return slog.String("target", hostport) }

// HTTPStatusAttr is the status code of an HTTP answer.
func HTTPStatusAttr(code int) slog.Attr { return slog.Int("http_status", code) }

// InstanceAttr is the id of one replica of the server.
func InstanceAttr(id string) slog.Attr { return slog.String("instance", id) }

// SessionKindAttr is what a session was opened for: a thread, the console, a workflow, a dashboard or a project.
func SessionKindAttr(kind string) slog.Attr { return slog.String("session_kind", kind) }

// NameAttr is the name people know the thing an event is about by.
func NameAttr(name string) slog.Attr { return slog.String("name", name) }

// KindAttr says which sort of thing an event is about, where one line serves several.
func KindAttr(kind string) slog.Attr { return slog.String("kind", kind) }

// LabelAttr is the label a workflow or a dashboard is filed under.
func LabelAttr(label string) slog.Attr { return slog.String("label", label) }

// StateAttr is the state something is in or moved to.
func StateAttr(state string) slog.Attr { return slog.String("state", state) }

// OutcomeAttr says how something ended.
func OutcomeAttr(outcome string) slog.Attr { return slog.String("outcome", outcome) }

// BytesAttr is a size in bytes.
func BytesAttr[N int | int64](n N) slog.Attr { return slog.Int64("bytes", int64(n)) }

// IntervalAttr is how often something recurs.
func IntervalAttr(d time.Duration) slog.Attr { return slog.Duration("interval", d) }

// LimitAttr is the bound an event ran into or was given.
func LimitAttr(n int) slog.Attr { return slog.Int("limit", n) }

// QueryAttr is what a search or a lookup asked for.
func QueryAttr(query string) slog.Attr { return slog.String("query", query) }

// SiteAttr is the site of a service that has more than one, such as a Datadog region.
func SiteAttr(site string) slog.Attr { return slog.String("site", site) }

// RegionAttr is a cloud region.
func RegionAttr(region string) slog.Attr { return slog.String("region", region) }

// AddrAttr is the address a listener serves on.
func AddrAttr(addr string) slog.Attr { return slog.String("addr", addr) }

// VersionAttr is the version of the thing an event is about.
func VersionAttr(version string) slog.Attr { return slog.String("version", version) }

// ConfirmationAttr is the id of a confirmation a person was asked for.
func ConfirmationAttr(id string) slog.Attr { return slog.String("confirmation", id) }

// OperationAttr names what was being done, where one line serves several operations.
func OperationAttr(name string) slog.Attr { return slog.String("operation", name) }

// MessageAttr is the timestamp that names a Slack message.
func MessageAttr(ts string) slog.Attr { return slog.String("message_ts", ts) }

// PanicAttr is the value a recovered panic carried.
func PanicAttr(value any) slog.Attr { return slog.String("panic", fmt.Sprint(value)) }

// StackAttr is the stack of the goroutine an event happened on.
func StackAttr(stack []byte) slog.Attr { return slog.String("stack", string(stack)) }

// FromAttr is where the time window an event covers starts, as its source writes it.
func FromAttr(t string) slog.Attr { return slog.String("from", t) }

// UntilAttr is where the time window an event covers ends, as its source writes it.
func UntilAttr(t string) slog.Attr { return slog.String("until", t) }

// MetricAttr is the name of a metric.
func MetricAttr(name string) slog.Attr { return slog.String("metric", name) }

// EnabledAttr says whether the thing an event is about is switched on.
func EnabledAttr(on bool) slog.Attr { return slog.Bool("enabled", on) }

// TriggerAttr is what set a run or a tick off.
func TriggerAttr(by string) slog.Attr { return slog.String("trigger", by) }

// ManagedByAttr is what a workflow, dashboard, project or skill is managed by: git or the console.
func ManagedByAttr(by string) slog.Attr { return slog.String("managed_by", by) }

// RunAsAttr is the service principal unattended work runs as.
func RunAsAttr(service string) slog.Attr { return slog.String("run_as", service) }

// DelayAttr is how long something waits before it happens.
func DelayAttr(d time.Duration) slog.Attr { return slog.Duration("delay", d) }

// FailuresAttr is how many times in a row something failed.
func FailuresAttr(n int) slog.Attr { return slog.Int("failures", n) }

// CharsAttr is the length of a text, in characters.
func CharsAttr(n int) slog.Attr { return slog.Int("chars", n) }

// FieldAttr is the name of one field of a document or a ticket.
func FieldAttr(name string) slog.Attr { return slog.String("field", name) }

// ChangeAttr says what was done to the thing an event is about.
func ChangeAttr(what string) slog.Attr { return slog.String("change", what) }

// FoldersAttr lists folders by name or path.
func FoldersAttr(names []string) slog.Attr { return slog.Any("folders", names) }

// MovedFromAttr is where the thing an event is about was before it moved.
func MovedFromAttr(from string) slog.Attr { return slog.String("moved_from", from) }

// ProviderAttr is the service model calls go to.
func ProviderAttr(name string) slog.Attr { return slog.String("provider", name) }

// MonthsAttr is how many months of data an event covers.
func MonthsAttr(n int) slog.Attr { return slog.Int("months", n) }

// MethodAttr is the method of an HTTP request.
func MethodAttr(method string) slog.Attr { return slog.String("method", method) }

// ExpiresAttr is when a sign-in or a token runs out.
func ExpiresAttr(at time.Time) slog.Attr { return slog.Time("expires", at) }

// ContentTypeAttr is the media type of a file or an answer.
func ContentTypeAttr(mime string) slog.Attr { return slog.String("content_type", mime) }

// PageNumberAttr is which page of a paged listing an event is about, counted from one.
func PageNumberAttr(n int) slog.Attr { return slog.Int("page_number", n) }

// ConnectionAttr is the name a deployment gave one of its database connections.
func ConnectionAttr(name string) slog.Attr { return slog.String("connection", name) }

// WarehouseAttr is the id of a Databricks SQL warehouse.
func WarehouseAttr(id string) slog.Attr { return slog.String("warehouse", id) }

// OrganizationAttr is the id of an organization in the service an event is about.
func OrganizationAttr(id string) slog.Attr { return slog.String("organization", id) }

// ServiceAccountAttr is the address of a service account.
func ServiceAccountAttr(email string) slog.Attr { return slog.String("service_account", email) }

// ScopeAttr is what a sign-in or a setting is limited to.
func ScopeAttr(scope string) slog.Attr { return slog.String("scope", scope) }

// DatasourceAttr is the uid of a Grafana datasource.
func DatasourceAttr(uid string) slog.Attr { return slog.String("datasource", uid) }

// SpreadsheetAttr is the id of a spreadsheet.
func SpreadsheetAttr(id string) slog.Attr { return slog.String("spreadsheet", id) }

// ConversationAttr is the id of a recorded or chat conversation.
func ConversationAttr(id string) slog.Attr { return slog.String("conversation", id) }

// RecordingAttr is the id of a call recording.
func RecordingAttr(id string) slog.Attr { return slog.String("recording", id) }

// MeetingAttr is the id of a meeting.
func MeetingAttr(id string) slog.Attr { return slog.String("meeting", id) }

// HeaderAttr is the name of an HTTP header.
func HeaderAttr(name string) slog.Attr { return slog.String("header", name) }

// MonthAttr is a calendar month as its data is filed, such as 2026-01.
func MonthAttr(key string) slog.Attr { return slog.String("month", key) }

// CommentAttr is the id of a comment in the system it was written in.
func CommentAttr(id string) slog.Attr { return slog.String("comment", id) }

// LabelsAttr lists the labels of a pull request or a ticket.
func LabelsAttr(names []string) slog.Attr { return slog.Any("labels", names) }

// FieldsAttr lists fields of a document or a ticket by name.
func FieldsAttr(names []string) slog.Attr { return slog.Any("fields", names) }

// FolderAttr is the id of a folder.
func FolderAttr(id string) slog.Attr { return slog.String("folder", id) }

// JiraProjectAttr is the key of a Jira project.
func JiraProjectAttr(key string) slog.Attr { return slog.String("jira_project", key) }

// WorkflowRunAttr is the id of a run of a repository's CI workflow.
func WorkflowRunAttr(id int64) slog.Attr { return slog.Int64("workflow_run", id) }
