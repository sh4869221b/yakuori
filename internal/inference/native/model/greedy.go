package model

import (
	"context"
	"errors"
	"math"
	"slices"
)

// Forwarder evaluates a prompt or continuation and returns the logits of the
// last position. Position zero starts a new request, including recurrent state.
type Forwarder interface {
	Forward(ctx context.Context, ids []int, pos int) ([]float32, error)
}

// Greedy never sends a stop token to the caller. Each call owns one independent
// sequence, even when the same engine performed the preceding translation.
func Greedy(ctx context.Context, f Forwarder, ids []int, budget int, stops []int, emit func(int)) error {
	if len(ids) == 0 || budget <= 0 {
		return errors.New("empty prompt or generation budget")
	}
	pos := 0
	var next [1]int
	for range budget {
		if err := ctx.Err(); err != nil {
			return err
		}
		best, err := nextToken(ctx, f, ids, pos)
		if err != nil {
			return err
		}
		pos += len(ids)
		if err := ctx.Err(); err != nil {
			return err
		}
		if slices.Contains(stops, best) {
			return nil
		}
		emit(best)
		next[0] = best
		ids = next[:]
	}
	return ctx.Err()
}

// A resident decoder can select the next token without transferring the
// entire vocabulary. Selection must keep the first index on ties.
func nextToken(ctx context.Context, f Forwarder, ids []int, pos int) (int, error) {
	if g, ok := f.(interface {
		ForwardToken(context.Context, []int, int) (int, error)
	}); ok {
		return g.ForwardToken(ctx, ids, pos)
	}
	logits, err := f.Forward(ctx, ids, pos)
	if err != nil {
		return 0, err
	}
	best := -1
	peak := float32(math.Inf(-1))
	for i, v := range logits {
		if v > peak {
			best, peak = i, v
		}
	}
	if best < 0 || math.IsInf(float64(peak), 1) {
		return 0, errors.New("invalid decoder logits")
	}
	return best, nil
}
