package workerruntime

import (
	"context"

	"nelvi/internal/nar"
	"nelvi/internal/narstore"
	"nelvi/internal/store"
)

const Protocol = "nelvi.worker/1"
const JobType = "nar.worker"

type Invocation struct {
	Job       store.WorkerJob
	Component narstore.ResolvedComponent
	Worker    nar.WorkerDefinition
	Input     any
}

type HostCall func(context.Context, Invocation, string, map[string]any) (any, error)
type Progress func(store.JobProgress)

type ExecutionError struct {
	Code      string
	Message   string
	Retryable bool
}

func (e *ExecutionError) Error() string {
	if e == nil {
		return "worker execution failed"
	}
	if e.Message != "" {
		return e.Message
	}
	return e.Code
}
