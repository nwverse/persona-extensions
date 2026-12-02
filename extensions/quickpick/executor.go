package main

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Runner executes an approved proposal's ExecSpec.
// In production it dispatches to the configured Persona tool/action; in tests it can be injected.
type Runner func(ctx context.Context, p Proposal) (string, error)

// Executor coordinates the 5-second undo window, cancellation, and background execution.
type Executor struct {
	store      *Store
	runner     Runner
	undoWindow time.Duration
	onUpdate   func()

	ctx    context.Context
	cancel context.CancelFunc

	mu     sync.Mutex
	timers map[ProposalID]*time.Timer
	wg     sync.WaitGroup
}

func NewExecutor(store *Store, runner Runner, undoWindow time.Duration, onUpdate func()) *Executor {
	if runner == nil {
		runner = defaultRunner
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Executor{
		store:      store,
		runner:     runner,
		undoWindow: undoWindow,
		onUpdate:   onUpdate,
		ctx:        ctx,
		cancel:     cancel,
		timers:     make(map[ProposalID]*time.Timer),
	}
}

func defaultRunner(_ context.Context, p Proposal) (string, error) {
	if p.ExecSpec.Target != "" {
		return fmt.Sprintf("dispatched %s on %s", p.ExecSpec.Tool, p.ExecSpec.Target), nil
	}
	return fmt.Sprintf("dispatched %s", p.ExecSpec.Tool), nil
}

// Decide applies a user decision and schedules execution if approved.
func (e *Executor) Decide(id ProposalID, decision Decision, decisionID DecisionID, note string) (DecideResult, error) {
	res, err := e.store.ApplyDecision(id, decision, decisionID, note)
	if err != nil {
		return res, err
	}
	if !res.Idempotent && decision == DecisionApprove {
		e.schedule(res.Proposal)
	}
	e.notifyUpdate()
	return res, nil
}

// Undo cancels any pending undo-window timer and rolls back the proposal in the store.
func (e *Executor) Undo(id ProposalID) (Proposal, error) {
	e.mu.Lock()
	if t, ok := e.timers[id]; ok {
		t.Stop()
		delete(e.timers, id)
	}
	e.mu.Unlock()

	p, err := e.store.Undo(id)
	if err != nil {
		return Proposal{}, err
	}
	e.notifyUpdate()
	return p, nil
}

// Requeue puts a deferred/rejected/failed proposal back into the pending deck.
func (e *Executor) Requeue(id ProposalID) (Proposal, error) {
	p, err := e.store.Requeue(id)
	if err != nil {
		return Proposal{}, err
	}
	e.notifyUpdate()
	return p, nil
}

func (e *Executor) schedule(p Proposal) {
	delay := e.undoWindow
	if p.Status == StatusQueued || delay <= 0 {
		e.wg.Add(1)
		go func() {
			defer e.wg.Done()
			e.run(p.ID)
		}()
		return
	}

	e.mu.Lock()
	if old, ok := e.timers[p.ID]; ok {
		old.Stop()
	}
	e.timers[p.ID] = time.AfterFunc(delay, func() {
		e.mu.Lock()
		delete(e.timers, p.ID)
		e.mu.Unlock()

		select {
		case <-e.ctx.Done():
			return
		default:
		}
		e.wg.Add(1)
		defer e.wg.Done()
		e.run(p.ID)
	})
	e.mu.Unlock()
}

func (e *Executor) run(id ProposalID) {
	p, ok, err := e.store.TransitionExecution(id, []ProposalStatus{StatusUndoWait, StatusQueued}, StatusRunning, "", "")
	if err != nil || !ok {
		e.notifyUpdate()
		return
	}
	e.notifyUpdate()

	summary, runErr := e.runner(e.ctx, p)
	if runErr != nil {
		_, _, _ = e.store.TransitionExecution(id, []ProposalStatus{StatusRunning}, StatusFailed, "", runErr.Error())
	} else {
		_, _, _ = e.store.TransitionExecution(id, []ProposalStatus{StatusRunning}, StatusDone, summary, "")
	}
	e.notifyUpdate()
}

func (e *Executor) notifyUpdate() {
	if e.onUpdate != nil {
		e.onUpdate()
	}
}

// Close stops all pending undo timers and waits for running dispatches to finish.
func (e *Executor) Close() {
	e.cancel()
	e.mu.Lock()
	for id, t := range e.timers {
		t.Stop()
		delete(e.timers, id)
	}
	e.mu.Unlock()
	e.wg.Wait()
}
