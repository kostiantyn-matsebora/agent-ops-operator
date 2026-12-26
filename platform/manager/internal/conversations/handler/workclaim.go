package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/kostiantyn-matsebora/agent-ops-operator/platform/manager/internal/conversations/contract"
)

// ClaimWork serves GET /work: it hands the claiming pod the next unit of its
// conversation, long-polling up to the requested wait. Nothing waiting is an
// empty answer, not an error. The wait ends early when ctx does — the poll
// belongs to the pod's own request.
func (s *Work) ClaimWork(ctx context.Context, c contract.ClaimWork) (contract.WorkClaimed, error) {
	wait := min(c.WaitSeconds, contract.MaxClaimWaitSeconds)
	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	for {
		unit, served, err := s.tryDispatch(ctx, c.Conversation, c.Pod, time.Until(deadline))
		if err != nil {
			return contract.WorkClaimed{}, err
		}
		if served {
			raw, err := json.Marshal(unit)
			if err != nil {
				return contract.WorkClaimed{}, fmt.Errorf("serialize the work unit: %w", err)
			}
			return contract.WorkClaimed{Unit: raw}, nil
		}
		if time.Now().After(deadline) {
			return contract.WorkClaimed{}, nil
		}
		select {
		case <-ctx.Done():
			return contract.WorkClaimed{}, nil
		case <-time.After(workRecheck):
		}
	}
}

// FinishWork serves POST /work/done: the report payload in, success out. It
// runs the domain logic with the processor's base context.
func (s *Work) FinishWork(d contract.WorkDone) (contract.WorkRecorded, error) {
	if err := s.processWorkDone(context.Background(), d); err != nil {
		return contract.WorkRecorded{}, err
	}
	return contract.WorkRecorded{}, nil
}

// RecordContextReport serves POST /work/context: one context-sync operation.
func (s *Work) RecordContextReport(rep contract.ContextReport) (struct{}, error) {
	return s.recordContextReport(rep)
}
