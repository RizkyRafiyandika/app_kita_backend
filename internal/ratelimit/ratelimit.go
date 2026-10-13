package ratelimit

import (
	"context"
	"time"
)

type Rule struct {
	Capacity        float64
	RefillPerSecond float64
}

func RuleFromWindow(max int, window time.Duration) Rule {
	return Rule{
		Capacity:        float64(max),
		RefillPerSecond: float64(max) / window.Seconds(),
	}
}

func RulePerSecond(perSecond float64, burst int) Rule {
	return Rule{
		Capacity:        float64(burst),
		RefillPerSecond: perSecond,
	}
}

type Decision struct {
	Allowed    bool
	RetryAfter time.Duration
	Remaining  int
}

type Limiter interface {
	Allow(ctx context.Context, key string, rule Rule) (Decision, error)

	Refund(ctx context.Context, key string, rule Rule)
}
