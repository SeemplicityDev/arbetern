package commands

import (
	"log/slog"

	"github.com/justmike1/arbetern/internal/logs"
)

var (
	logger        = logs.For("commands")
	toolboxLogger = logs.For("toolbox")
	branchLogger  = logs.For("branch-manager")
	contextLogger = logs.For("user-context")
	catalogLogger = logs.For("catalog")
	dbAuditLogger = logs.For("db-audit")
)

func callLogger(userID, channelID string) *slog.Logger {
	return logger.With(logs.UserAttr(userID), logs.ChannelAttr(channelID))
}

func postedToAttr(channel string) slog.Attr { return slog.String("posted_to", channel) }

func resolvedUserAttr(id string) slog.Attr { return slog.String("resolved_user", id) }

func oldestAttr(ts string) slog.Attr { return slog.String("oldest", ts) }

func latestAttr(ts string) slog.Attr { return slog.String("latest", ts) }

func runesAttr(n int) slog.Attr { return slog.Int("runes", n) }

func partsAttr(n int) slog.Attr { return slog.Int("parts", n) }

func fileAttr(id string) slog.Attr { return slog.String("file", id) }

func aggregatesAttr(ids []string) slog.Attr { return slog.Any("aggregates", ids) }

func aggregateAttr(id string) slog.Attr { return slog.String("aggregate", id) }

func channelsAttr(ids []string) slog.Attr { return slog.Any("channels", ids) }

func channelCountAttr(n int) slog.Attr { return slog.Int("channel_count", n) }

func identityAttr(id string) slog.Attr { return slog.String("identity", id) }

func peopleAttr(n int) slog.Attr { return slog.Int("people", n) }

func writtenAttr(n int) slog.Attr { return slog.Int("written", n) }

func summarisedAttr(n int) slog.Attr { return slog.Int("summarised", n) }

func summaryFailuresAttr(n int) slog.Attr { return slog.Int("summaries_failed", n) }

func summariesWaitingAttr(n int) slog.Attr { return slog.Int("summaries_waiting", n) }

func staleRemovedAttr(n int) slog.Attr { return slog.Int("stale_removed", n) }

func summarizerBusyAttr(yes bool) slog.Attr { return slog.Bool("summarizer_busy", yes) }

func ownerAttr(name string) slog.Attr { return slog.String("owner", name) }

func baseAttr(name string) slog.Attr { return slog.String("base_branch", name) }

func draftAttr(yes bool) slog.Attr { return slog.Bool("draft", yes) }

func createdAttr(yes bool) slog.Attr { return slog.Bool("created", yes) }

func commitAttr(sha string) slog.Attr { return slog.String("commit", sha) }

func ciJobAttr(name string) slog.Attr { return slog.String("ci_job", name) }

func reposAttr(n int) slog.Attr { return slog.Int("repos", n) }

func unreadableAttr(n int) slog.Attr { return slog.Int("unreadable", n) }

func reviewThreadAttr(id int64) slog.Attr { return slog.Int64("review_thread", id) }

func titleChangedAttr(yes bool) slog.Attr { return slog.Bool("title_changed", yes) }

func descriptionChangedAttr(yes bool) slog.Attr { return slog.Bool("description_changed", yes) }

func accountAttr(id string) slog.Attr { return slog.String("account_id", id) }

func teamAttr(name string) slog.Attr { return slog.String("team", name) }

func sprintAttr(id int) slog.Attr { return slog.Int("sprint", id) }

func fromStateAttr(name string) slog.Attr { return slog.String("from_state", name) }

func transitionAttr(name string) slog.Attr { return slog.String("transition", name) }

func linkedTicketAttr(key string) slog.Attr { return slog.String("linked_ticket", key) }

func clauseAttr(jql string) slog.Attr { return slog.String("clause", jql) }

func strategyAttr(name string) slog.Attr { return slog.String("strategy", name) }

func jiraDashboardAttr(id string) slog.Attr { return slog.String("jira_dashboard", id) }

func jiraFilterAttr(id string) slog.Attr { return slog.String("jira_filter", id) }

func confluencePageAttr(id string) slog.Attr { return slog.String("confluence_page", id) }

func spaceAttr(key string) slog.Attr { return slog.String("space", key) }

func changedAttr(yes bool) slog.Attr { return slog.Bool("changed", yes) }

func callerAttr(who string) slog.Attr { return slog.String("caller", who) }

func succeededAttr(n int) slog.Attr { return slog.Int("succeeded", n) }

func failedAttr(n int) slog.Attr { return slog.Int("failed", n) }

func truncatedAttr(yes bool) slog.Attr { return slog.Bool("truncated", yes) }

func rowsAttr(n int) slog.Attr { return slog.Int("rows", n) }

func filterAttr(expr string) slog.Attr { return slog.String("filter", expr) }

func groupByAttr(by ...string) slog.Attr { return slog.Any("group_by", by) }

func fingerprintAttr(print string) slog.Attr { return slog.String("fingerprint", print) }

func decisionAttr(verdict string) slog.Attr { return slog.String("decision", verdict) }

func statementAttr(id string) slog.Attr { return slog.String("statement", id) }

func granularityAttr(name string) slog.Attr { return slog.String("granularity", name) }

func dimensionAttr(name string) slog.Attr { return slog.String("dimension", name) }

func bucketAttr(name string) slog.Attr { return slog.String("bucket", name) }

func workgroupAttr(name string) slog.Attr { return slog.String("workgroup", name) }

func databaseAttr(name string) slog.Attr { return slog.String("database", name) }

func catalogAttr(name string) slog.Attr { return slog.String("catalog", name) }

func tableAttr(name string) slog.Attr { return slog.String("table", name) }

func scannedBytesAttr(n int64) slog.Attr { return slog.Int64("bytes_scanned", n) }

func queryIDAttr(id string) slog.Attr { return slog.String("query_id", id) }

func databaseCountAttr(n int) slog.Attr { return slog.Int("database_count", n) }

func tableCountAttr(n int) slog.Attr { return slog.Int("table_count", n) }

func columnCountAttr(n int) slog.Attr { return slog.Int("column_count", n) }

func workgroupCountAttr(n int) slog.Attr { return slog.Int("workgroup_count", n) }

func grandTotalAttr(chc float64) slog.Attr { return slog.Float64("grand_total_chc", chc) }

func measureAttr(name string) slog.Attr { return slog.String("measure", name) }

func monitorAttr(id string) slog.Attr { return slog.String("monitor", id) }

func datadogDashboardAttr(id string) slog.Attr { return slog.String("datadog_dashboard", id) }

func dbmScopeAttr(scope string) slog.Attr { return slog.String("dbm_scope", scope) }

func sortAttr(by string) slog.Attr { return slog.String("sort", by) }

func aggregationAttr(name string) slog.Attr { return slog.String("aggregation", name) }

func baselineDaysAttr(days int) slog.Attr { return slog.Int("baseline_days", days) }

func grafanaDashboardAttr(uid string) slog.Attr { return slog.String("grafana_dashboard", uid) }

func panelAttr(id int) slog.Attr { return slog.Int("panel", id) }

func refAttr(id string) slog.Attr { return slog.String("ref", id) }

func rangeAttr(window string) slog.Attr { return slog.String("range", window) }

func teamGivenAttr(yes bool) slog.Attr { return slog.Bool("team_given", yes) }

func workspaceAttr(id string) slog.Attr { return slog.String("workspace", id) }

func queryCountAttr(n int) slog.Attr { return slog.Int("query_count", n) }

func mergedAttr(n int) slog.Attr { return slog.Int("merged", n) }

func inlinedAttr(n int) slog.Attr { return slog.Int("inlined", n) }

func categoryAttr(id string) slog.Attr { return slog.String("category", id) }

func scannedAttr(n int) slog.Attr { return slog.Int("scanned", n) }

func cachedAttr(yes bool) slog.Attr { return slog.Bool("cached", yes) }

func articleAttr(id string) slog.Attr { return slog.String("article", id) }

func excludedTagsAttr(n int) slog.Attr { return slog.Int("excluded_tags", n) }

func keptAttr(n int) slog.Attr { return slog.Int("kept", n) }

func noteAttr(id string) slog.Attr { return slog.String("note", id) }

func tagsAttr(names []string) slog.Attr { return slog.Any("tags", names) }

func contactAttr(id string) slog.Attr { return slog.String("contact", id) }

func dealAttr(id string) slog.Attr { return slog.String("deal", id) }

func salesforceObjectAttr(name string) slog.Attr { return slog.String("salesforce_object", name) }

func cveAttr(id string) slog.Attr { return slog.String("cve", id) }

func packageAttr(name string) slog.Attr { return slog.String("package", name) }

func rootsAttr(n int) slog.Attr { return slog.Int("roots", n) }

func pinnedAttr(yes bool) slog.Attr { return slog.Bool("pinned", yes) }

func folderCountAttr(n int) slog.Attr { return slog.Int("folder_count", n) }

func sourceFileAttr(id string) slog.Attr { return slog.String("source_file", id) }

func offsetAttr(bytes int64) slog.Attr { return slog.Int64("offset", bytes) }

func binaryAttr(yes bool) slog.Attr { return slog.Bool("binary", yes) }

func requestsAttr(n int) slog.Attr { return slog.Int("requests", n) }
