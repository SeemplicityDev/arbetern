package commands

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/justmike1/arbetern/internal/store"
)

// UserContextMerge counts what MergeUserContext found and changed.
type UserContextMerge struct {
	Users   int // people with documents under another label
	Sources int // documents under another label
	Entries int // entries their merged documents hold
	Dropped int // entries over the store's limits, oldest first
	Written int // merged documents written
	Removed int // source documents deleted
}

// MergeUserContext folds each person's documents under any other label into the one under UserContextLabel, newest entries kept within the store's limits, and deletes the sources; without apply it only counts.
func MergeUserContext(ctx context.Context, b *store.Backend, indexed, apply bool) (UserContextMerge, error) {
	var out UserContextMerge
	objs, err := b.List(ctx, userContextPrefix)
	if err != nil {
		return out, err
	}
	sources := map[string][]string{}
	for _, o := range objs {
		from, user, ok := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(o.Key, userContextPrefix), ".json"), "/")
		if !ok || !strings.HasSuffix(o.Key, ".json") || from == UserContextLabel || !safeIDRe.MatchString(from) || !safeIDRe.MatchString(user) {
			continue
		}
		sources[user] = append(sources[user], o.Key)
	}
	maxEntries, maxBytes := userContextMaxEntries, userContextMaxDocBytes
	if indexed {
		maxEntries, maxBytes = userContextMaxEntriesIndexed, userContextMaxDocBytesIndexed
	}
	var errs []error
users:
	for user, keys := range sources {
		out.Users++
		out.Sources += len(keys)
		var found []userContextEntry
		for _, key := range keys {
			doc, _, err := store.GetJSON[userContextDoc](ctx, b, key)
			if err != nil {
				errs = append(errs, fmt.Errorf("read %s: %w", key, err))
				continue users
			}
			found = append(found, doc.Entries...)
		}
		target := userContextKey(user)
		var kept, dropped int
		var wrote bool
		err := updateDoc(ctx, b, target, func(d *userContextDoc) bool {
			before := len(d.Entries)
			d.Entries, dropped = mergeEntries(d.Entries, found, maxEntries, maxBytes)
			kept = len(d.Entries)
			wrote = apply && (dropped > 0 || kept != before)
			return wrote
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("write %s: %w", target, err))
			continue
		}
		out.Entries += kept
		out.Dropped += dropped
		if wrote {
			out.Written++
		}
		if !apply {
			continue
		}
		for _, key := range keys {
			if err := b.Delete(ctx, key, ""); err != nil {
				errs = append(errs, err)
				continue
			}
			out.Removed++
		}
	}
	return out, errors.Join(errs...)
}

func mergeEntries(have, add []userContextEntry, maxEntries, maxBytes int) ([]userContextEntry, int) {
	seen := map[string]bool{}
	var doc userContextDoc
	for _, list := range [][]userContextEntry{have, add} {
		for _, e := range list {
			if !seen[e.ID] {
				seen[e.ID] = true
				doc.Entries = append(doc.Entries, e)
			}
		}
	}
	sort.SliceStable(doc.Entries, func(i, j int) bool { return doc.Entries[i].At.Before(doc.Entries[j].At) })
	dropped := 0
	for len(doc.Entries) > 1 && (len(doc.Entries) > maxEntries || doc.size() > maxBytes) {
		doc.Entries = doc.Entries[1:]
		dropped++
	}
	return doc.Entries, dropped
}
