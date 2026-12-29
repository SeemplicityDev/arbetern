package backend

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/safego"
	"github.com/justmike1/arbetern/internal/store"
	"github.com/justmike1/arbetern/internal/ttlcache"
)

const (
	folderCountTTL     = 10 * time.Minute
	folderCountTimeout = 5 * time.Minute
	folderCountHold    = 500 * time.Millisecond
	folderCountsAtOnce = 8
	maxFolderCounts    = 2048
)

// FolderTotal is how much one folder holds.
type FolderTotal struct {
	Objects      int       `json:"objects"`
	Bytes        int64     `json:"bytes"`
	LastModified time.Time `json:"last_modified,omitzero"`
	Partial      bool      `json:"partial,omitempty"` // at least this much: the count did not get to the end
}

// S3 keeps no totals: counting a folder takes a listing of all of it, so that runs in the background and is shared.
type folderCounter struct {
	store  *store.Backend
	counts *ttlcache.Keyed[string, *folderCount]
	slots  chan struct{}
}

type folderCount struct {
	folder  string
	started atomic.Bool
	done    chan struct{}
	total   *FolderTotal // set before done is closed, nil when the folder could not be listed
}

func newFolderCounter(b *store.Backend) *folderCounter {
	return &folderCounter{
		store: b,
		counts: ttlcache.NewKeyed(folderCountTTL, maxFolderCounts, func(_ context.Context, folder string) (*folderCount, error) {
			return &folderCount{folder: folder, done: make(chan struct{})}, nil
		}),
		slots: make(chan struct{}, folderCountsAtOnce),
	}
}

func (c *folderCounter) totals(ctx context.Context, folders []string) (map[string]FolderTotal, bool) {
	counts := make([]*folderCount, len(folders))
	var due []*folderCount
	for i, folder := range folders {
		// Not on ctx: a caller that leaves here would keep the folders it has marked as started from ever being counted.
		n, _ := c.counts.Get(context.Background(), folder)
		if n.started.CompareAndSwap(false, true) {
			due = append(due, n)
		}
		counts[i] = n
	}
	if len(due) > 0 {
		safego.Go("state: count folders", func() { c.count(due) })
	}

	// Most folders are counted within the hold, which spares the caller asking again.
	hold, cancel := context.WithTimeout(ctx, folderCountHold)
	defer cancel()
	for _, n := range counts {
		select {
		case <-n.done:
		case <-hold.Done():
		}
	}
	known, counting := make(map[string]FolderTotal, len(counts)), false
	for _, n := range counts {
		select {
		case <-n.done:
			if n.total != nil {
				known[n.folder] = *n.total
			}
		default:
			counting = true
		}
	}
	return known, counting
}

func (c *folderCounter) count(due []*folderCount) {
	ctx, cancel := context.WithTimeout(context.Background(), folderCountTimeout)
	defer cancel()
	var wg sync.WaitGroup
	for _, n := range due {
		c.slots <- struct{}{}
		wg.Add(1)
		safego.Go("state: count a folder", func() {
			defer wg.Done()
			defer func() { <-c.slots }()
			defer close(n.done)
			n.total = c.total(ctx, n.folder)
		})
	}
	wg.Wait()
}

func (c *folderCounter) total(ctx context.Context, folder string) *FolderTotal {
	var t FolderTotal
	err := c.store.Each(ctx, folder, func(o store.Object) {
		t.Objects++
		t.Bytes += o.Size
		if o.LastModified.After(t.LastModified) {
			t.LastModified = o.LastModified
		}
	})
	if err == nil {
		return &t
	}
	logger.Warn("a state folder was counted only in part", logs.PathAttr(folder), logs.CountAttr(t.Objects), logs.ErrAttr(err))
	if t.Objects == 0 {
		return nil
	}
	return &FolderTotal{Objects: t.Objects, Bytes: t.Bytes, Partial: true}
}
