// Package budget limits the rows each caller may look up over a sliding hour, across every replica.
package budget

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/justmike1/arbetern/internal/logs"
	"github.com/justmike1/arbetern/internal/store"
)

const (
	keyPrefix   = "budgets/lookup-rows/"
	maxAttempts = 8
)

// ErrExhausted is returned when a reservation would go past the limit.
var ErrExhausted = errors.New("the hourly lookup budget is used up")

// Budget is one limit over every caller. It is safe for concurrent use.
type Budget struct {
	b     *store.Backend
	limit int
	now   func() time.Time
}

type counter struct {
	Rows int `json:"rows"`
}

// Reservation is rows set aside for one call.
type Reservation struct {
	key       string
	rows      int
	remaining int
}

// New returns a budget of limit rows per caller per hour, kept in b.
func New(b *store.Backend, limit int) *Budget {
	return &Budget{b: b, limit: limit, now: time.Now}
}

// Limit returns the rows each caller may look up per hour.
func (bg *Budget) Limit() int { return bg.limit }

func callerKey(who string, hour int64) string {
	sum := sha256.Sum256([]byte(who))
	return fmt.Sprintf("%s%s/%d.json", keyPrefix, hex.EncodeToString(sum[:8]), hour)
}

func (bg *Budget) rows(ctx context.Context, key string) (int, string, error) {
	c, tag, err := store.GetJSON[counter](ctx, bg.b, key)
	if errors.Is(err, store.ErrNotFound) {
		return 0, "", nil
	}
	if err != nil {
		return 0, "", err
	}
	return c.Rows, tag, nil
}

// Reserve sets aside rows for who, or returns ErrExhausted.
func (bg *Budget) Reserve(ctx context.Context, who string, rows int) (Reservation, error) {
	now := bg.now().Unix()
	hour, into := now/3600, now%3600
	previous, _, err := bg.rows(ctx, callerKey(who, hour-1))
	if err != nil {
		return Reservation{}, err
	}
	// The previous hour counts for the share of it still inside the last sixty minutes.
	carried := int(math.Ceil(float64(previous) * (1 - float64(into)/3600)))
	key := callerKey(who, hour)
	for range maxAttempts {
		used, tag, err := bg.rows(ctx, key)
		if err != nil {
			return Reservation{}, err
		}
		if carried+used+rows > bg.limit {
			return Reservation{}, ErrExhausted
		}
		cond := store.Condition{IfMatch: tag}
		if tag == "" {
			cond = store.Condition{IfNoneMatch: true}
		}
		_, err = store.PutJSON(ctx, bg.b, key, counter{Rows: used + rows}, cond)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		if err != nil {
			return Reservation{}, err
		}
		if tag == "" {
			bg.forget(ctx, callerKey(who, hour-2))
		}
		return Reservation{key: key, rows: rows, remaining: bg.limit - carried - used - rows}, nil
	}
	return Reservation{}, errors.New("the lookup budget is busy; try again")
}

// Settle gives back what a reservation did not use and returns the rows still available this hour.
func (bg *Budget) Settle(ctx context.Context, r Reservation, used int) int {
	unused := r.rows - min(max(used, 0), r.rows)
	if unused == 0 {
		return r.remaining
	}
	for range maxAttempts {
		rows, tag, err := bg.rows(ctx, r.key)
		if err != nil || tag == "" {
			break
		}
		_, err = store.PutJSON(ctx, bg.b, r.key, counter{Rows: max(rows-unused, 0)}, store.Condition{IfMatch: tag})
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		if err != nil {
			logger.Warn("unused lookup rows could not be given back", logs.CountAttr(unused), logs.ErrAttr(err))
		}
		break
	}
	return r.remaining + unused
}

func (bg *Budget) forget(ctx context.Context, key string) {
	if err := bg.b.Delete(ctx, key, ""); err != nil {
		logger.Warn("an old counter could not be removed", logs.ErrAttr(err))
	}
}
