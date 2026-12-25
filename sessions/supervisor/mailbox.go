package supervisor

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/justmike1/arbetern/sessions"
)

const (
	maxBatchEvents = 50
	maxBatchBytes  = 256 << 10
)

type poller struct {
	gw    *gateway
	wait  time.Duration
	pause time.Duration
	out   chan sessions.PollResponse

	mu     sync.Mutex
	ack    string
	busy   bool
	cancel context.CancelFunc
}

func newPoller(gw *gateway, wait, pause time.Duration) *poller {
	return &poller{gw: gw, wait: wait, pause: pause, out: make(chan sessions.PollResponse)}
}

// finished releases the turn: the poll in flight still says busy, so it is cut and the next one carries the ack.
func (p *poller) finished(key string) {
	p.mu.Lock()
	p.ack, p.busy = key, false
	if p.cancel != nil {
		p.cancel()
	}
	p.mu.Unlock()
}

func (p *poller) run(ctx context.Context, fatal func(error)) {
	for ctx.Err() == nil {
		p.mu.Lock()
		req := sessions.PollRequest{Ack: p.ack, Busy: p.busy}
		pctx, cancel := context.WithCancel(ctx)
		p.cancel = cancel
		p.mu.Unlock()

		began := time.Now()
		var res sessions.PollResponse
		err := p.gw.post(pctx, sessions.PathPoll, p.wait, req, &res)
		cut := pctx.Err() != nil
		cancel()
		switch {
		case errors.Is(err, errGone):
			fatal(err)
			return
		case err != nil && cut:
			continue
		case err != nil:
			sleep(ctx, p.pause)
			continue
		}

		p.mu.Lock()
		if req.Ack != "" && p.ack == req.Ack {
			p.ack = ""
		}
		if res.Prompt != nil {
			p.busy = true
		}
		p.mu.Unlock()

		if res.Prompt == nil && res.Control == "" {
			if time.Since(began) < p.pause/10 {
				sleep(ctx, p.pause/10)
			}
			continue
		}
		select {
		case p.out <- res:
		case <-ctx.Done():
			return
		}
		if res.Control != "" {
			sleep(ctx, p.pause)
		}
	}
}

type uploader struct {
	gw      *gateway
	retry   time.Duration
	timeout time.Duration
	wake    chan struct{}
	moved   chan struct{}

	mu    sync.Mutex
	queue []sessions.Event
	seq   int64
	done  int64
}

func newUploader(gw *gateway, retry time.Duration) *uploader {
	return &uploader{gw: gw, retry: retry, timeout: 30 * time.Second, wake: make(chan struct{}, 1), moved: make(chan struct{}, 1)}
}

func (u *uploader) add(e sessions.Event) int64 {
	u.mu.Lock()
	u.seq++
	e.Seq, e.At = u.seq, time.Now().UTC()
	u.queue = append(u.queue, e)
	seq := u.seq
	u.mu.Unlock()
	notify(u.wake)
	return seq
}

func (u *uploader) accepted() int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.done
}

func (u *uploader) idle() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.done == u.seq
}

func (u *uploader) batch() []sessions.Event {
	u.mu.Lock()
	defer u.mu.Unlock()
	size, n := 0, 0
	for n < len(u.queue) && n < maxBatchEvents {
		size += len(u.queue[n].Text)
		for name, value := range u.queue[n].Args {
			size += len(name) + len(value)
		}
		if n > 0 && size > maxBatchBytes {
			break
		}
		n++
	}
	return append([]sessions.Event(nil), u.queue[:n]...)
}

// The gateway stores a batch under its first sequence number and ignores a second write there, so a retry must send the very same batch.
func (u *uploader) run(ctx context.Context, fatal func(error)) {
	for {
		batch := u.batch()
		if len(batch) == 0 {
			select {
			case <-ctx.Done():
				return
			case <-u.wake:
			}
			continue
		}
		for {
			err := u.gw.post(ctx, sessions.PathEvents, u.timeout, sessions.EventsRequest{Events: batch}, nil)
			if err == nil {
				break
			}
			if errors.Is(err, errGone) {
				fatal(err)
				return
			}
			if !sleep(ctx, u.retry) {
				return
			}
		}
		u.mu.Lock()
		u.queue = u.queue[len(batch):]
		u.done = batch[len(batch)-1].Seq
		u.mu.Unlock()
		notify(u.moved)
	}
}

func (u *uploader) drain(ctx context.Context) bool {
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for !u.idle() {
		select {
		case <-ctx.Done():
			return false
		case <-u.moved:
		case <-tick.C:
		}
	}
	return true
}

func notify(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}
