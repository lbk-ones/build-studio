package workflow

import (
	"context"
	"time"
)

type Policy struct {
	TimeoutSeconds int
	Always         bool
	PostFor        int
}

// Run executes an approved sequence. A step failure permits eligible cleanup
// steps. A reporting or persistence failure stops the sequence immediately.
func Run(ctx context.Context, steps []Policy, execute func(context.Context, int) (stepError, engineError error)) error {
	began := make([]bool, len(steps))
	var failure error
	for i, step := range steps {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if step.PostFor > 0 {
			if step.PostFor > i || !began[step.PostFor-1] {
				continue
			}
		} else if failure != nil && !step.Always {
			continue
		}
		began[i] = true
		stepCtx, stop := context.WithCancel(ctx)
		if step.TimeoutSeconds > 0 {
			stop()
			stepCtx, stop = context.WithTimeout(ctx, time.Duration(step.TimeoutSeconds)*time.Second)
		}
		stepErr, engineErr := execute(stepCtx, i)
		stop()
		if engineErr != nil {
			return engineErr
		}
		if failure == nil {
			failure = stepErr
		}
	}
	return failure
}
