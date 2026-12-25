package gateway

import (
	"context"
	"slices"
	"testing"
	"time"

	routeengine "xlyra/server/internal/router"
)

func TestRunAttemptLoopPreAttemptChecks(t *testing.T) {
	t.Parallel()

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	cases := []struct {
		name    string
		ctx     context.Context
		loop    attemptLoop
		numbers []int
		end     attemptEnd
		made    int
	}{
		{name: "attempt without an upstream result still counts", ctx: context.Background(), loop: attemptLoop{made: 1, maxAttempts: 3}, numbers: []int{2, 3}, end: attemptsExhausted, made: 3},
		{name: "cap already reached", ctx: cancelled, loop: attemptLoop{made: 3, maxAttempts: 3, stopOnContextEnd: true}, end: attemptsExhausted, made: 3},
		{name: "deadline passed", ctx: context.Background(), loop: attemptLoop{deadline: time.Now().Add(-time.Second)}, end: attemptsOverBudget},
		{name: "context ended", ctx: cancelled, loop: attemptLoop{stopOnContextEnd: true}, end: attemptsCancelled},
		{name: "context ignored", ctx: cancelled, numbers: []int{1, 2, 3}, end: attemptsExhausted, made: 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var numbers []int
			loop := tc.loop
			loop.candidates = make([]routeengine.Candidate, 3)
			loop.run = func(_ routeengine.Candidate, _ int, number int) candidateRun {
				numbers = append(numbers, number)
				return candidateRun{passed: true}
			}
			outcome := Handler{}.runAttemptLoop(tc.ctx, loop)

			if outcome.end != tc.end || outcome.made != tc.made && tc.made != 0 || !slices.Equal(numbers, tc.numbers) {
				t.Fatalf("end=%d made=%d numbers=%v, want end=%d made=%d numbers=%v", outcome.end, outcome.made, numbers, tc.end, tc.made, tc.numbers)
			}
		})
	}
}
