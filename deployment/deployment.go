// Package deployment tells sessions how this deployment of arbetern is set up, as its configuration says.
package deployment

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/justmike1/arbetern/browser"
	"github.com/justmike1/arbetern/config"
	"github.com/justmike1/arbetern/downloads"
	"github.com/justmike1/arbetern/internal/gitopssync"
)

// Source is where one kind of thing is defined: a path of a git repository, or the console when Repo is empty.
type Source struct {
	Owner    string
	Repo     string
	Branch   string
	Path     string
	Interval time.Duration
	Prune    bool
}

// Facts is what sessions are told of a deployment's configuration: no credential, and nothing of the infrastructure it runs on.
type Facts struct {
	Console    string
	Workflows  Source
	Dashboards Source
	Projects   Source
	Skills     Source
	ProjectsOn bool

	MaxOpen      int
	MaxPerPerson int
	MaxSteps     int
	MaxSubagents int
	Idle         time.Duration
	Lifetime     time.Duration

	Planner  bool
	Provider string
	// Models and Integrations are what the running server found, which the configuration alone does not say.
	Models       []string
	Integrations []string

	BrowserHosts  []string
	BrowserSignIn string
	DownloadHosts []string
	// AttachmentMaxMB is the largest file a code session may hand over, zero when it hands none over; AttachmentDays is how long one is kept.
	AttachmentMaxMB int
	AttachmentDays  int
	Sensitive       []string
	Desktop         bool
	Subscriptions   bool
	Gateway         bool
}

// FromConfig reads the facts a configuration holds.
func FromConfig(c *config.Config) Facts {
	r := c.Runtime
	source := func(kind string, g config.GitOps) Source {
		if g.Repo == "" || !c.GitHubConfigured() {
			return Source{}
		}
		return Source{
			Owner: g.Owner, Repo: g.Repo, Branch: g.Branch, Prune: g.Prune,
			Path: gitopssync.BasePath(g.BasePath, kind), Interval: gitopssync.PollInterval(g.Interval),
		}
	}
	f := Facts{
		Console:    strings.TrimRight(strings.TrimSpace(c.AppURL), "/"),
		Workflows:  source("workflows", c.WorkflowsGitOps),
		Dashboards: source("dashboards", c.DashboardsGitOps),
		Skills:     source("skills", c.SkillsGitOps),
		ProjectsOn: c.ProjectsEnabled,

		MaxOpen: r.SessionsMaxOpen, MaxPerPerson: r.SessionsMaxPerPerson, MaxSteps: r.SessionsMaxSteps, MaxSubagents: r.SessionsMaxSubagents,
		Idle: r.SessionsIdleTimeout, Lifetime: r.SessionsMaxLifetime,

		Planner:  r.PlannerURL != "",
		Provider: r.ModelProvider,

		BrowserSignIn: r.BrowserLoginOrigin, Sensitive: r.SensitiveIntegrations, Desktop: r.DesktopEnabled, Subscriptions: r.SubscriptionsEnabled, Gateway: r.GatewayEnabled,
		AttachmentMaxMB: r.SessionsAttachmentMaxMB, AttachmentDays: r.SessionsAttachmentDays,
	}
	if hosts, err := browser.ParseHosts(r.BrowserHosts); err == nil {
		f.BrowserHosts = hosts.Names()
	}
	if hosts, err := downloads.ParseHosts(r.DownloadHosts); err == nil {
		f.DownloadHosts = hosts.Names()
	}
	if c.ProjectsEnabled {
		f.Projects = source("projects", c.ProjectsGitOps)
	}
	return f
}

// Text is the facts as every session reads them, one a line.
func (f Facts) Text() string {
	var lines []string
	add := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	if f.Console != "" {
		add("Console: %s", f.Console)
	}
	add("Workflows: %s", f.Workflows.text("workflow", "made and changed in the console"))
	add("Dashboards: %s", f.Dashboards.text("dashboard", "made by a session's create_dashboard tool and changed in the console"))
	if f.ProjectsOn {
		add("Projects: on; %s", f.Projects.text("project", "made and changed in the console"))
	} else {
		add("Projects: off for this deployment.")
	}
	add("Skills: %s", f.Skills.text("skill", "written and changed in the console"))
	add("Sessions: at most %d open at once and %d a person; one ends after %s without activity or %s in all; a request takes at most %d steps.",
		f.MaxOpen, f.MaxPerPerson, compact(f.Idle), compact(f.Lifetime), f.MaxSteps)
	if f.Planner {
		add("Planner: on. It reads a person's opening request and picks the session's model, pod size and skills.")
	} else {
		add("Planner: off. Every request runs on the default model, on a pod for any kind of work.")
	}
	if len(f.Models) > 0 {
		add("Models: %s, served through %s.", strings.Join(f.Models, ", "), f.Provider)
	}
	if f.MaxSubagents > 0 {
		add("Subagents of workflow tasks: a task that sets subagents runs at most %d at once.", f.MaxSubagents)
	} else {
		add("Subagents of workflow tasks: none.")
	}
	if len(f.BrowserHosts) > 0 {
		signIn := "signed out"
		if f.BrowserSignIn != "" {
			signIn = "signed in to " + f.BrowserSignIn + " as a test account"
		}
		add("Browser of code sessions: reaches %s; it starts %s.", strings.Join(f.BrowserHosts, ", "), signIn)
	} else {
		add("Browser of code sessions: none.")
	}
	if len(f.DownloadHosts) > 0 {
		add("Downloads of code sessions: from %s.", strings.Join(f.DownloadHosts, ", "))
	} else {
		add("Downloads of code sessions: none.")
	}
	if f.AttachmentMaxMB > 0 {
		add("Files of code sessions: one hands over files of up to %d MB each; they are kept for %d days, on the session's page in the console, and posted in the Slack thread of a session that answers there.", f.AttachmentMaxMB, f.AttachmentDays)
	} else {
		add("Files of code sessions: none are handed over.")
	}
	if len(f.Sensitive) > 0 {
		add("Sensitive integrations, whose results are never stored: %s.", strings.Join(f.Sensitive, ", "))
	}
	if len(f.Integrations) > 0 {
		add("Integrations set up: %s.", strings.Join(slices.Sorted(slices.Values(f.Integrations)), ", "))
	}
	if f.Desktop {
		add("Desktop app: people may link it to their sign-in.")
	}
	if f.Subscriptions {
		add("Subscriptions: a person may connect their own plan at an AI provider in the console, and the sessions of that person run on it until its limit is reached.")
	}
	if f.Gateway {
		add("Gateway: a person may connect their own MCP client, such as Claude Code, which then reads the integrations, the skills and what is remembered with that person's access. The console's Gateway page says how.")
	}
	return strings.Join(lines, "\n")
}

func (s Source) text(kind, madeWithoutGit string) string {
	if s.Repo == "" {
		return madeWithoutGit + "."
	}
	repo := s.Repo
	if s.Owner != "" {
		repo = s.Owner + "/" + s.Repo
	}
	branch := "its default branch"
	if s.Branch != "" {
		branch = "branch " + s.Branch
	}
	removed := "what a removed file defined stays as it is"
	if s.Prune {
		removed = "what a removed file defined is deleted"
	}
	folder := "under " + s.Path
	if s.Path == "" {
		folder = "at its root"
	}
	return fmt.Sprintf("synced from git every %s: one JSON file a %s in the repository %s %s on %s; %s. Others are %s.",
		compact(s.Interval), kind, repo, folder, branch, removed, madeWithoutGit)
}

func compact(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
