package gateway

import (
	"context"
	"time"

	routeengine "xlyra/server/internal/router"
)

type attemptStep int

const (
	attemptNext attemptStep = iota
	attemptRetry
	attemptStop
	attemptAccept
)

type attemptEnd int

const (
	attemptsExhausted attemptEnd = iota
	attemptsServed
	attemptsStopped
	attemptsCancelled
	attemptsResponseStarted
	attemptsOverBudget
)

type candidateRun struct {
	result       gatewayAttemptResult
	passed       bool
	countAbandon bool
}

type attemptLoop struct {
	candidates       []routeengine.Candidate
	deadline         time.Time
	made             int
	maxAttempts      int
	stopOnContextEnd bool
	run              func(candidate routeengine.Candidate, index int, number int) candidateRun
	settle           func(candidate routeengine.Candidate, result gatewayAttemptResult, retries int) attemptStep
}

type attemptOutcome struct {
	end    attemptEnd
	made   int
	result gatewayAttemptResult
}

func (h Handler) runAttemptLoop(ctx context.Context, loop attemptLoop) attemptOutcome {
	made := loop.made
	capped := func() bool { return loop.maxAttempts > 0 && made >= loop.maxAttempts }
	contextEnded := func() bool { return loop.stopOnContextEnd && ctx.Err() != nil }

	for index, candidate := range loop.candidates {
		for retries := 0; ; retries++ {
			if capped() {
				return attemptOutcome{end: attemptsExhausted, made: made}
			}
			if !loop.deadline.IsZero() && !time.Now().Before(loop.deadline) {
				return attemptOutcome{end: attemptsOverBudget, made: made}
			}
			if contextEnded() {
				return attemptOutcome{end: attemptsCancelled, made: made}
			}
			made++
			run := loop.run(candidate, index, made)
			if run.passed {
				break
			}
			result := run.result
			if result.success {
				h.clearCooldownAfterRecovery(ctx, candidate)
			} else if result.errorType == "downstream_client_cancelled" || contextEnded() {
				if run.countAbandon {
					h.cooldownAfterClientAbandon(ctx, candidate, result)
				}
				return attemptOutcome{end: attemptsCancelled, made: made, result: result}
			} else {
				h.cooldownAfterFailure(ctx, candidate, result)
				if result.responseStarted {
					return attemptOutcome{end: attemptsResponseStarted, made: made, result: result}
				}
			}
			step := loop.settle(candidate, result, retries)
			if step == attemptAccept {
				return attemptOutcome{end: attemptsServed, made: made, result: result}
			}
			if step == attemptStop {
				return attemptOutcome{end: attemptsStopped, made: made, result: result}
			}
			if step != attemptRetry {
				break
			}
		}
		if capped() {
			break
		}
		if contextEnded() {
			return attemptOutcome{end: attemptsCancelled, made: made}
		}
	}
	return attemptOutcome{end: attemptsExhausted, made: made}
}
