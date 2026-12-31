package subscriptions

import (
	"bufio"
	"context"
	"errors"
	"io"
	"time"

	"github.com/justmike1/arbetern/internal/kube"
	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
)

const (
	// A long conversation takes a while to be read before its answer starts; past this the call is made elsewhere.
	firstEventWait = 90 * time.Second
	// The provider reports the plan's limits after the answer, for which nobody is kept waiting.
	drainWait = 15 * time.Second
	maxOutput = 128 << 20

	refusedFor = time.Hour
	modelHold  = 30 * time.Minute
	// How long a model is left alone that is paid for apart from the plan, when the provider does not say until when.
	paidModelHold  = 24 * time.Hour
	requestPause   = 10 * time.Minute
	transientPause = time.Minute
)

// Ask puts a model call to the person's own subscription; ok is false when the deployment's provider has to take it.
func (r *Registry) Ask(ctx context.Context, person string, c Call) (answer *Answer, ok bool) {
	rec, p := r.serving(person, c.API, c.Model)
	if rec == nil {
		return nil, false
	}
	if rec.heldFor(c.Model, r.now()) || r.paused(rec.Pod, sessionKey(rec, c.Session)) {
		r.fellBack(rec)
		return nil, false
	}
	if rec = r.latest(ctx, rec); rec == nil {
		return nil, false
	}
	if rec.heldFor(c.Model, r.now()) {
		r.fellBack(rec)
		return nil, false
	}
	answer, failure := r.ask(ctx, rec, p, c)
	if failure == nil {
		return answer, true
	}
	if ctx.Err() == nil {
		logger.Warn("a subscription did not answer, so the deployment's own provider takes the call", logs.UserAttr(person), logs.ProviderAttr(rec.Provider), podAttr(rec.Pod), logs.SessionAttr(c.Session), logs.ModelAttr(c.Model), logs.ReasonAttr(failure.Detail))
		r.settle(ctx, rec, c, failure)
		r.fellBack(rec)
	}
	return nil, false
}

func sessionKey(rec *record, session string) string { return rec.Pod + " session " + session }

// settle keeps what a failure says about the calls to come; a reached limit was stored when the provider reported it.
func (r *Registry) settle(ctx context.Context, rec *record, c Call, f *Failure) {
	now := r.now()
	switch f.Kind {
	case FailedToken:
		r.update(ctx, rec, func(cur *record) {
			cur.Hold, cur.Problem = &Hold{Reason: holdRefused, Since: now.UTC(), Until: now.Add(refusedFor).UTC()}, nil
		})
	case FailedModel:
		until := now.Add(modelHold)
		if f.Until.After(now) {
			until = f.Until
		}
		r.update(ctx, rec, func(cur *record) { cur.holdModel(c.Model, until, now) })
	case FailedRequest:
		r.pause(sessionKey(rec, c.Session), now.Add(requestPause))
	case FailedLimit, FailedForNow:
		r.pause(rec.Pod, now.Add(transientPause))
	}
	if f.Kind != FailedLimit && f.Kind != FailedToken {
		r.update(ctx, rec, func(cur *record) { cur.Problem = &Problem{Detail: f.Detail, At: now.UTC()} })
	}
}

// Answer is a model call's answer as it streams in, for one reader. It ends early when the context of Ask does.
type Answer struct {
	r       *Registry
	rec     record
	model   string
	lines   *bufio.Reader
	reader  Reader
	stop    func()
	failed  func(*Failure)
	unhook  func() bool
	first   *Event
	usage   Usage
	limited bool // the provider reported the plan's limits
	ended   bool
	closed  bool
}

func (r *Registry) ask(ctx context.Context, rec *record, p Provider, c Call) (*Answer, *Failure) {
	cmd, err := p.Command(c)
	if err != nil {
		return nil, &Failure{Kind: FailedRequest, Detail: err.Error()}
	}
	// The command outlives the request by the moment the plan's limits take to arrive.
	run, cancel := context.WithCancel(context.WithoutCancel(ctx))
	out, in := io.Pipe()
	safego.Go("subscriptions: exec", func() { _ = in.CloseWithError(r.pods.Exec(run, rec.Pod, cmd.Args, cmd.Stdin, in)) })
	c.Body = nil
	a := &Answer{
		r: r, rec: *rec, model: c.Model, lines: bufio.NewReader(io.LimitReader(out, maxOutput)), reader: cmd.Output,
		stop: func() { cancel(); _ = out.Close() },
		failed: func(f *Failure) {
			// A call that was given up says nothing about the plan.
			if ctx.Err() == nil {
				r.settle(ctx, rec, c, f)
			}
		},
	}
	a.unhook = context.AfterFunc(ctx, a.stop)
	slow := time.AfterFunc(firstEventWait, a.stop)
	ev, failure := a.next()
	if !slow.Stop() && failure != nil {
		failure = &Failure{Detail: "it did not start to answer in time"}
	}
	if failure != nil {
		a.Close()
		return nil, failure
	}
	a.first = &ev
	return a, nil
}

// Next returns the next event of the answer, and io.EOF after the last. Any other error means that the answer broke off.
func (a *Answer) Next() (Event, error) {
	if a.first != nil {
		ev := *a.first
		a.first = nil
		return ev, nil
	}
	if a.ended {
		return Event{}, io.EOF
	}
	ev, failure := a.next()
	if failure != nil {
		a.Close()
		// The session repeats the call, which then finds the plan left alone for a while.
		a.failed(failure)
		return Event{}, failure
	}
	return ev, nil
}

// Usage is what the call took so far; ended is true once Next has returned the last event.
func (a *Answer) Usage() (u Usage, ended bool) { return a.usage, a.ended }

// Close gives up the rest of the answer. It does nothing once the answer has ended.
func (a *Answer) Close() {
	if a.ended || a.closed {
		return
	}
	a.closed = true
	a.stop()
	a.r.answered(&a.rec, a.usage, false)
}

func (a *Answer) next() (Event, *Failure) {
	for {
		reply, err := a.read()
		if reply.Usage != (Usage{}) {
			a.usage = reply.Usage
		}
		switch {
		case reply.Failure != nil:
			return Event{}, reply.Failure
		case reply.Event != nil && reply.Last:
			a.ended = true
			a.unhook()
			a.r.answered(&a.rec, a.usage, true)
			safego.Go("subscriptions: limits", a.drain)
			return *reply.Event, nil
		case reply.Event != nil:
			return *reply.Event, nil
		case err != nil:
			return Event{}, outcome(err)
		}
	}
}

func (a *Answer) read() (Reply, error) {
	line, err := a.lines.ReadBytes('\n')
	if len(line) == 0 {
		return Reply{}, err
	}
	reply := a.reader.Read(line)
	if reply.Limits != nil {
		a.limited = true
		a.r.reported(&a.rec, a.model, *reply.Limits)
	}
	return reply, err
}

// drain waits for the plan's limits and no longer: after some answers, such as one that was cut short, the command line would ask again by itself.
func (a *Answer) drain() {
	defer a.stop()
	defer time.AfterFunc(drainWait, a.stop).Stop()
	for !a.limited {
		if _, err := a.read(); err != nil {
			return
		}
	}
}

func (a *Answer) finish() *Failure {
	for {
		_, err := a.Next()
		var failure *Failure
		switch {
		case err == io.EOF:
			return nil
		case errors.As(err, &failure):
			return failure
		}
	}
}

func outcome(err error) *Failure {
	var exit *kube.ExitError
	switch {
	case errors.As(err, &exit):
		return &Failure{Detail: exit.Error()}
	case err == io.EOF:
		return &Failure{Detail: "the command ended without an answer"}
	}
	return &Failure{Detail: err.Error()}
}
