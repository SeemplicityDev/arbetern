package supervisor

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/mcpserver"
	"github.com/justmike1/arbetern/internal/text"
	"github.com/justmike1/arbetern/sessions"
)

const (
	subagentServer = "subagents"
	subagentTool   = "run"
	// callerMeta is where the engine names the session of its own a tool call comes from.
	callerMeta = "ai.opencode/sessionID"

	maxSubagentTasks  = 24
	maxSubagentName   = 80
	maxSubagentCall   = 1 << 20
	maxSubagentAnswer = 8 << 10
	// The engine hands the model a tool result of up to 50 KiB whole; a longer one it saves to a file.
	maxSubagentAnswers = 44 << 10
	// subagentTime bounds a call in a turn without a time limit of its own.
	subagentTime = 30 * time.Minute
	// A turn keeps one part in so many of its time and its steps for itself, to finish with what its subagents found.
	turnShare = 5
)

var (
	errTurnOver      = errors.New("the task ended")
	errCallDropped   = errors.New("nobody waited for its answer any more")
	errSubagentTime  = errors.New("the time this task has for subagents is over")
	errSubagentSteps = errors.New("the steps this task has for subagents are used up")
)

var subagentSpec = mcpserver.Tool{
	Name: subagentTool,
	Description: "Does parts of the current task side by side, each by a subagent: a conversation of its own, with the same tools, under the same rules. " +
		"Answers once all of them are done, with what each one answered. Only a task that says so may use it.\n" +
		"Use it for parts that do not need each other's results and take several steps each, such as separate checks, log searches or repositories. Do a single lookup yourself. Hand out everything that can run side by side in one call.\n" +
		"A subagent sees nothing of this conversation, so its prompt must hold all it needs: names, addresses, time ranges, file paths, the rules of this task that apply to its part, and what its answer should contain.\n" +
		"All of them share this session's workspace and its browser: give no two the same files to change, and leave the browser to one of them or to yourself.",
	Schema: json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{"tasks":{"type":"array","minItems":1,"maxItems":%d,"description":"The parts, in the order they should start.","items":{"type":"object","properties":{"name":{"type":"string","description":"The part in a few words, such as: logs of the orders service."},"prompt":{"type":"string","description":"Everything the subagent needs to do its part."}},"required":["name","prompt"]}}},"required":["tasks"]}`, maxSubagentTasks)),
}

const subagentNote = "This task may use subagents: the tool " + subagentServer + "_" + subagentTool + " does parts of it side by side, at most %d at a time, and answers once all are done. " +
	"When parts of the work do not need each other's results, hand them out together in one call instead of doing them one after another. Keep for yourself what takes a step or two."

const subagentRules = `Current UTC time: %s.
You are a subagent. The conversation that runs this session's task handed you the part below and waits for your answer.
- Do this part and nothing else. You see nothing of that conversation and nobody answers questions: where something is left open, decide, and say so in your answer.
- Your last message is your answer, and all that is read of your work: the result first, then the evidence the part asks for, in at most %d characters. Write anything longer to a file, if you have a shell, and name the file.
- You may be stopped before you are done, and then what you said last counts, so say what you have found as you go.
- Others may be at work in the same workspace: change only what your part names, and keep scratch files in a directory of your own.
- You cannot start subagents, and you do not end the task: never call ` + sessions.SubmitResultTool + `.

Your part: %s

%s`

type subagentTask struct {
	Name   string `json:"name"`
	Prompt string `json:"prompt"`
	// room is how much of its answer the task is given.
	room int
}

type subagentEnd struct {
	outcome string
	steps   int
	text    string
	// why says what kept it from finishing.
	why string
}

// subagents serves the tool that does parts of a turn side by side, each in a session of the engine's own. A call answers
// once all of its parts have ended, and none outlives the turn: the next one may run under other rules.
type subagents struct {
	s        *supervisor
	provider string
	model    string
	url      string
	http     *http.Server

	mu     sync.Mutex
	crew   *crew
	routes map[string]subagentRoute
}

type subagentRoute struct {
	events chan engineEvent
	left   chan struct{}
}

// crew is what the turn in progress may run.
type crew struct {
	turn    *turn
	ctx     context.Context
	stop    context.CancelCauseFunc
	timer   *time.Timer
	slots   chan struct{}
	calls   sync.WaitGroup
	started int
}

func setUpSubagents(s *supervisor, h *sessions.Harness) (*subagents, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	provider, _ := engineProvider(s.cfg.Gateway, h)
	a := &subagents{s: s, provider: provider, model: modelID(h), url: "http://" + ln.Addr().String() + sessions.PathMCP, routes: map[string]subagentRoute{}}
	a.http = &http.Server{Handler: http.HandlerFunc(a.serve), ReadHeaderTimeout: 30 * time.Second}
	go func() { _ = a.http.Serve(ln) }()
	return a, nil
}

// serve asks for the session's token, since a page in the session's browser can reach loopback addresses too.
func (a *subagents) serve(w http.ResponseWriter, req *http.Request) {
	if subtle.ConstantTimeCompare([]byte(req.Header.Get("Authorization")), []byte("Bearer "+a.s.cfg.Token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if req.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxSubagentCall))
	if err != nil {
		http.Error(w, "the request could not be read", http.StatusBadRequest)
		return
	}
	mcpserver.Server{Tools: func() []mcpserver.Tool { return []mcpserver.Tool{subagentSpec} }, Call: a.call}.Respond(req.Context(), w, body)
}

func (a *subagents) shutDown() {
	if a != nil {
		_ = a.http.Close()
	}
}

func (a *subagents) open(t *turn, may *sessions.Subagents) string {
	if a == nil || may == nil || may.AtOnce < 1 {
		return ""
	}
	c := &crew{turn: t, slots: make(chan struct{}, may.AtOnce)}
	c.ctx, c.stop = context.WithCancelCause(context.Background())
	if limit := time.Duration(may.TimeoutSeconds) * time.Second; limit > 0 {
		c.timer = time.AfterFunc(limit-limit/turnShare, func() { c.stop(errSubagentTime) })
	}
	a.mu.Lock()
	a.crew = c
	a.mu.Unlock()
	return fmt.Sprintf(subagentNote, may.AtOnce)
}

func (a *subagents) close() {
	if a == nil {
		return
	}
	a.mu.Lock()
	c := a.crew
	a.crew = nil
	a.mu.Unlock()
	if c == nil {
		return
	}
	c.stop(errTurnOver)
	if c.timer != nil {
		c.timer.Stop()
	}
	c.calls.Wait()
}

func (a *subagents) pass(e engineEvent) bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	to, ok := a.routes[e.Data.SessionID]
	a.mu.Unlock()
	if !ok {
		return false
	}
	if strings.HasSuffix(e.Type, ".delta") {
		return true
	}
	select {
	case to.events <- e:
	case <-to.left:
	}
	return true
}

func (a *subagents) route(session string) (events <-chan engineEvent, leave func()) {
	to := subagentRoute{events: make(chan engineEvent, 256), left: make(chan struct{})}
	a.mu.Lock()
	a.routes[session] = to
	a.mu.Unlock()
	return to.events, func() {
		a.mu.Lock()
		delete(a.routes, session)
		a.mu.Unlock()
		close(to.left)
	}
}

func parseSubagentTasks(args json.RawMessage) (tasks []subagentTask, problem string) {
	var in struct {
		Tasks []subagentTask `json:"tasks"`
	}
	if json.Unmarshal(args, &in) != nil || len(in.Tasks) == 0 {
		return nil, `Send the parts as {"tasks": [{"name": "...", "prompt": "..."}]}.`
	}
	if len(in.Tasks) > maxSubagentTasks {
		return nil, fmt.Sprintf("One call takes at most %d parts: put related ones together, or start the rest in a second call.", maxSubagentTasks)
	}
	for i := range in.Tasks {
		t := &in.Tasks[i]
		if t.Name, t.Prompt = strings.Join(strings.Fields(t.Name), " "), strings.TrimSpace(t.Prompt); t.Name == "" || t.Prompt == "" {
			return nil, fmt.Sprintf("Part %d needs both a name and a prompt.", i+1)
		}
		t.Name, t.room = clip(t.Name, maxSubagentName), min(maxSubagentAnswer, maxSubagentAnswers/len(in.Tasks))
	}
	return in.Tasks, ""
}

func (a *subagents) join(caller string, parts int) (c *crew, first int, problem string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c = a.crew
	switch {
	case c == nil:
		return nil, 0, "This task runs without subagents: do its work in this conversation."
	case caller != c.turn.session:
		return nil, 0, "Only the conversation of the task itself starts subagents: do this part yourself."
	}
	if a.stepsSpent(c.turn.steps.Load()) {
		c.stop(errSubagentSteps)
	}
	if c.ctx.Err() != nil {
		return nil, 0, fmt.Sprintf("No subagent can start any more: %s. Finish the task yourself.", context.Cause(c.ctx))
	}
	first = c.started + 1
	c.started += parts
	c.calls.Add(1)
	return c, first, ""
}

func (a *subagents) stepsSpent(n int64) bool {
	most := int64(a.s.maxSteps)
	return most > 0 && n >= most-most/turnShare
}

func (a *subagents) call(ctx context.Context, in mcpserver.Call) (string, bool) {
	tasks, problem := parseSubagentTasks(in.Args)
	if problem != "" {
		return problem, true
	}
	var caller string
	_ = json.Unmarshal(in.Meta[callerMeta], &caller)
	c, first, problem := a.join(caller, len(tasks))
	if problem != "" {
		return problem, true
	}
	defer c.calls.Done()
	return subagentReport(tasks, a.run(ctx, c, first, tasks))
}

func (a *subagents) run(asked context.Context, c *crew, first int, tasks []subagentTask) []subagentEnd {
	ctx, stop := context.WithCancelCause(c.ctx)
	defer stop(nil)
	defer context.AfterFunc(asked, func() { stop(errCallDropped) })()
	if c.timer == nil {
		defer time.AfterFunc(subagentTime, func() { stop(errSubagentTime) }).Stop()
	}
	ends := make([]subagentEnd, len(tasks))
	var working sync.WaitGroup
	for i, task := range tasks {
		select {
		case c.slots <- struct{}{}:
			x := a.s.newExchange("", c.turn.key, first+i)
			x.emit(sessions.Event{Type: sessions.EventSubagentStarted, Text: task.Name, Args: map[string]string{"prompt": text.Truncate(task.Prompt, sessions.MaxArgValue)}})
			working.Go(func() {
				defer func() { <-c.slots }()
				ends[i] = a.work(ctx, c, &x, task)
			})
		case <-ctx.Done():
			ends[i] = subagentEnd{outcome: sessions.OutcomeInterrupted, why: "it was not started: " + context.Cause(ctx).Error()}
		}
	}
	working.Wait()
	return ends
}

// A call has failed only when it brought nothing: what a stopped subagent had found is still an answer.
func subagentReport(tasks []subagentTask, ends []subagentEnd) (report string, failed bool) {
	parts := make([]string, len(ends))
	failed = true
	for i, end := range ends {
		status, answer := "done", strings.TrimSpace(end.text)
		if end.why != "" {
			status = "not finished: " + end.why
		}
		failed = failed && end.why != "" && answer == ""
		if room := tasks[i].room; len(answer) > room {
			answer = clip(answer, room) + fmt.Sprintf("\n(cut at %d characters)", room)
		}
		parts[i] = fmt.Sprintf("<subagent name=%q status=%q>\n%s\n</subagent>", tasks[i].Name, status, orDefault(answer, "(it said nothing)"))
	}
	return strings.Join(parts, "\n\n"), failed
}

func (a *subagents) work(ctx context.Context, c *crew, x *exchange, task subagentTask) subagentEnd {
	end := a.follow(ctx, c, x, task)
	x.closeSteps()
	if end.why != "" {
		x.note("the subagent did not finish: " + end.why)
	}
	x.emit(sessions.Event{Type: sessions.EventSubagentEnded, Outcome: end.outcome, Steps: end.steps, Text: end.text})
	return end
}

func (a *subagents) follow(ctx context.Context, c *crew, x *exchange, task subagentTask) (end subagentEnd) {
	var said string
	ended := func(outcome, why string) subagentEnd {
		end.outcome, end.why, end.text = outcome, why, x.whole(said)
		return end
	}
	answered := func() bool {
		switch {
		case x.complete(said):
			said = orDefault(x.reply(), said)
			ended(sessions.OutcomeSucceeded, "")
			return true
		case len(x.said) > 0:
			said = ""
		}
		return false
	}
	stopped := func() subagentEnd {
		return ended(sessions.OutcomeInterrupted, context.Cause(ctx).Error())
	}
	session, err := a.s.api.createSession(ctx, a.provider, a.model)
	switch {
	case ctx.Err() != nil:
		return stopped()
	case err != nil:
		return ended(sessions.OutcomeFailed, "it could not be started: "+err.Error())
	}
	x.session = session
	events, leave := a.route(session)
	defer a.halt(x)
	defer leave()
	defer x.resume()
	prompt := fmt.Sprintf(subagentRules, time.Now().UTC().Format("2006-01-02 15:04:05"), task.room, task.Name, task.Prompt)
	if err := a.s.api.prompt(ctx, session, x.id, prompt); err != nil && ctx.Err() == nil {
		return ended(sessions.OutcomeFailed, "it could not be given its prompt: "+err.Error())
	}
	quiet := time.NewTimer(a.s.cfg.tune.quiet)
	defer quiet.Stop()
	look := time.NewTicker(a.s.cfg.tune.flush)
	defer look.Stop()
	for {
		select {
		case <-ctx.Done():
			return stopped()
		case <-a.s.proc.Done():
			return ended(sessions.OutcomeFailed, "the engine exited")
		case n := <-x.pause.asked:
			x.learnNeed(n)
			if answered() {
				return end
			}
		case <-look.C:
			if !x.paused() {
				x.lookAtLeftovers(time.Now())
			} else if answered() {
				return end
			}
			continue
		case <-quiet.C:
			switch finish, over := x.settled(ctx); {
			case x.paused():
			case over && finish == "stop":
				if answered() {
					return end
				}
			case over:
				return ended(sessions.OutcomeFailed, "it ended without an answer")
			}
		case e := <-events:
			switch e.Type {
			case "session.step.started":
				x.resume()
				end.steps++
				if a.stepsSpent(c.turn.steps.Add(1)) {
					c.stop(errSubagentSteps)
				}
			case "session.text.ended":
				if strings.TrimSpace(e.Data.Text) != "" {
					said = e.Data.Text
				}
			case "session.execution.started":
				x.resume()
			case "session.execution.succeeded":
				if answered() {
					return end
				}
			case "session.execution.failed":
				return ended(sessions.OutcomeFailed, orDefault(e.Data.errorText(), "the engine gave no reason"))
			case "session.execution.interrupted":
				return ended(sessions.OutcomeInterrupted, "the engine stopped it")
			default:
				x.observe(e)
			}
		}
		quiet.Reset(a.s.cfg.tune.quiet)
	}
}

// halt returns once nothing runs in the subagent's session any more, and has the engine forget it, so that nothing it
// left behind can wake it. What an engine does not stop would go on under the rules of the next turn, so that engine
// goes, and the session with it.
func (a *subagents) halt(x *exchange) {
	ctx, cancel := context.WithTimeout(context.Background(), a.s.cfg.tune.engineStop)
	defer cancel()
	if !a.s.idle(ctx, x.session) {
		select {
		case <-a.s.proc.Done():
		default:
			x.note("the engine did not stop this subagent, so the session ends here")
			a.s.proc.Stop(2 * time.Second)
		}
		return
	}
	if err := a.s.api.remove(ctx, x.session); err != nil {
		a.s.log.Warn("a subagent that had ended could not be removed from the engine", subagentAttr(x.agent), logs.ErrAttr(err))
	}
}
