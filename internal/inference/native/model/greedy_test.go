package model

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type stepFunc func([]int, int) ([]float32, error)

func (f stepFunc) Forward(_ context.Context, ids []int, pos int) ([]float32, error) {
	return f(ids, pos)
}

func TestGreedyContinuation(t *testing.T) {
	var tokens []int
	prompt := []int{2, 3, 1}
	f := stepFunc(func(ids []int, pos int) ([]float32, error) {
		switch pos {
		case 0:
			if !slices.Equal(ids, prompt) {
				t.Fatalf("prompt %v", ids)
			}
			return []float32{-2, 1, 1, 0}, nil
		case 3:
			if !slices.Equal(ids, []int{1}) {
				t.Fatalf("continuation %v", ids)
			}
			return []float32{-2, 0, 0, 1}, nil
		}
		t.Fatalf("unexpected position %d", pos)
		return nil, nil
	})
	if err := Greedy(t.Context(), f, prompt, 4, []int{3}, func(id int) { tokens = append(tokens, id) }); err != nil || !slices.Equal(tokens, []int{1}) {
		t.Fatalf("tokens=%v err=%v", tokens, err)
	}
}

func TestGreedyCanceledInFlight(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := stepFunc(func([]int, int) ([]float32, error) {
		cancel()
		return []float32{1}, nil
	})
	err := Greedy(ctx, f, []int{0}, 1, nil, func(int) { t.Fatal("emitted after cancellation") })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
