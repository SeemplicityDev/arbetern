// Package origin names the entry path a turn or a pull request came from.
package origin

// Source is the entry path that produced a turn or opened a pull request.
type Source string

const (
	Slack Source = "slack"
	// Chat is the console; stored history and pull request markers carry the older word.
	Chat      Source = "chat"
	Workflow  Source = "workflow"
	Dashboard Source = "dashboard"
	Project   Source = "project"
)

// OrDefault returns Slack for an unset source.
func (s Source) OrDefault() Source {
	if s == "" {
		return Slack
	}
	return s
}
