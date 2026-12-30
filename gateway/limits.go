package gateway

import (
	"strings"
	"sync"

	"github.com/justmike1/arbetern/sessions"
)

type routeClass int

const (
	classPoll routeClass = iota
	classModel
	classGit
	classTools
	classOther
	classBrowser
	classDownload
	classAttach
	classes
)

// Requests of each kind one session may have open at once, those of its subagents included. A model request counts until
// its usage is stored, by when its conversation can have sent the next one; a browser tunnel counts for as long as it is open.
var classLimits = [classes]int{classPoll: 2, classModel: 2 * sessions.MaxSubagents, classGit: 8, classTools: 32, classOther: 4, classBrowser: 24, classDownload: 32, classAttach: 2}

func classOf(path string) routeClass {
	switch {
	case path == sessions.PathPoll:
		return classPoll
	case path == sessions.PathMCP:
		return classTools
	case strings.HasPrefix(path, sessions.PathModel+"/"), strings.HasPrefix(path, sessions.PathChat+"/"):
		return classModel
	case strings.HasPrefix(path, sessions.PathGit+"/"):
		return classGit
	case strings.HasPrefix(path, sessions.PathDownload+"/"):
		return classDownload
	case strings.HasPrefix(path, sessions.PathAttachments+"/"):
		return classAttach
	}
	return classOther
}

type limiter struct {
	mu   sync.Mutex
	open map[string]*[classes]int
}

func newLimiter() *limiter { return &limiter{open: map[string]*[classes]int{}} }

func (l *limiter) enter(session string, c routeClass) (leave func(), ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	counts := l.open[session]
	if counts == nil {
		counts = new([classes]int)
		l.open[session] = counts
	}
	if counts[c] >= classLimits[c] {
		return nil, false
	}
	counts[c]++
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		counts[c]--
		if *counts == ([classes]int{}) {
			delete(l.open, session)
		}
	}, true
}

// reservoir bounds the memory held by request bodies that are buffered whole before they are forwarded.
type reservoir struct {
	mu    sync.Mutex
	free  int64
	total int64
}

func newReservoir(total int64) *reservoir { return &reservoir{free: total, total: total} }

func (r *reservoir) take(n int64) (give func(), ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n > r.free {
		return nil, false
	}
	r.free -= n
	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			r.free += n
			r.mu.Unlock()
		})
	}, true
}
