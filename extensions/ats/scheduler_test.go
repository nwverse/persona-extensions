package main

import (
	"testing"
	"time"
)

func TestPickMachineSlotPrefersHealthyMachinesAndRespectsPins(t *testing.T) {
	machines := []MachineSlot{
		{Name: "machine-1", Title: "Primary", Online: true, Degraded: true, MaxSlots: 1},
		{Name: "machine-2", Online: true, MaxSlots: 2, RunningSlots: 1},
	}
	lastDispatched := map[string]time.Time{"machine-2": testStart}
	if idx, why := pickMachineSlot(machines, &Task{}, nil, lastDispatched); idx != 1 || why != "" {
		t.Fatalf("healthy slot: index=%d reason=%q", idx, why)
	}
	if idx, why := pickMachineSlot(machines, &Task{Machine: " primary "}, nil, lastDispatched); idx != 0 || why != "" {
		t.Fatalf("pinned slot: index=%d reason=%q", idx, why)
	}
	if idx, why := pickMachineSlot(machines[:1], &Task{}, nil, lastDispatched); idx != 0 || why != "" {
		t.Fatalf("only degraded slot: index=%d reason=%q", idx, why)
	}
	attempts := make([]Attempt, 4)
	for i := range attempts {
		attempts[i] = Attempt{Machine: "machine-2", State: StateFailed, ErrorClass: "gateway_error"}
	}
	if idx, why := pickMachineSlot(machines, &Task{LastFailedWorker: "machine-2:worker-standard", Attempts: attempts}, nil, lastDispatched); idx != 1 || why != "" {
		t.Fatalf("failure history outweighed current health: index=%d reason=%q", idx, why)
	}
	machines[1].RunningSlots = machines[1].MaxSlots
	if idx, why := pickMachineSlot(machines, &Task{}, nil, lastDispatched); idx != -1 || why != "no_free_machine_slots" {
		t.Fatalf("should wait for the healthy machine's slot: index=%d reason=%q", idx, why)
	}
}

func TestPickMachineSlotCountsEachGatewayFailure(t *testing.T) {
	machines := []MachineSlot{{Name: "machine-1", Online: true, MaxSlots: 1}, {Name: "machine-2", Online: true, MaxSlots: 1}}
	lastDispatched := map[string]time.Time{"machine-2": testStart}
	for _, class := range []string{"gateway_unreachable", "gateway_error"} {
		attempts := []Attempt{{Machine: "machine-1", State: StateFailed, ErrorClass: class}}
		for range 4 {
			attempts = append(attempts, Attempt{Machine: "machine-2", State: StateFailed})
		}
		attempts = append(attempts, Attempt{Machine: "machine-2", State: StateCanceled, ErrorClass: class})
		if idx, why := pickMachineSlot(machines, &Task{LastFailedWorker: "machine-2:worker-standard", Attempts: attempts}, nil, lastDispatched); idx != 1 || why != "" {
			t.Errorf("gateway failure %q should outweigh four ordinary failures and last worker bias: index=%d reason=%q", class, idx, why)
		}
	}
}

func TestPickMachineSlotPrefersLoadFailuresAndPinsOverRecency(t *testing.T) {
	lastDispatched := map[string]time.Time{"m1": testStart.Add(-time.Minute), "m4": testStart}
	for _, tc := range []struct {
		name             string
		runningSlots     int
		attempts         []Attempt
		lastFailedWorker string
		requiredMachine  string
	}{
		{name: "lower load ratio", runningSlots: 1},
		{name: "ordinary failure", attempts: []Attempt{{Machine: "m1", State: StateFailed}}},
		{name: "last failed worker", lastFailedWorker: "M1:worker-standard"},
		{name: "pinned to most recently dispatched machine", requiredMachine: " M4 "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			machines := []MachineSlot{
				{Name: "m1", Online: true, MaxSlots: 2, RunningSlots: tc.runningSlots},
				{Name: "m4", Online: true, MaxSlots: 4, RunningSlots: tc.runningSlots},
			}
			task := &Task{Machine: tc.requiredMachine, LastFailedWorker: tc.lastFailedWorker, Attempts: tc.attempts}
			if idx, why := pickMachineSlot(machines, task, nil, lastDispatched); idx != 1 || why != "" {
				t.Fatalf("index=%d reason=%q, want m4", idx, why)
			}
		})
	}
}

func TestPickOfflineRetrySlotPrefersReadyAlternate(t *testing.T) {
	for _, tc := range []struct {
		name, pin                        string
		busy, degraded, unready, cooling bool
		want                             int
	}{
		{name: "ready alternate", want: 1},
		{name: "pinned to recovered machine", pin: " primary ", want: 0},
		{name: "wait for busy alternate", busy: true, want: -1},
		{name: "exclude degraded alternate", degraded: true, want: 0},
		{name: "exclude unreachable launcher", unready: true, want: 0},
		{name: "exclude alternate on hook cooldown", cooling: true, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const alternate = "machine-2"
			machines := []MachineSlot{
				{Name: testMachine, Title: "Primary", Online: true, MaxSlots: 1},
				{Name: alternate, Online: true, Degraded: tc.degraded, MaxSlots: 1},
			}
			if tc.busy {
				machines[1].RunningSlots = 1
			}
			task := &Task{Machine: tc.pin, FailureReason: "machine_offline", Attempts: []Attempt{
				{Machine: alternate, State: StateFailed, ErrorClass: "gateway_error"},
				{Machine: testMachine, State: StateFailed, ErrorClass: "machine_offline"},
			}}
			ready := func(_ *Task, slot MachineSlot) bool { return slot.Name != alternate || !tc.unready }
			cooling := map[hookHost]bool{{alternate, effectiveAgentType(task.AgentType)}: tc.cooling}
			if idx, why := pickTaskMachineSlot(machines, task, cooling, nil, ready); idx != tc.want {
				t.Fatalf("picked slot %d (%q), want %d", idx, why, tc.want)
			}
		})
	}
}

func TestPickMachineSlotBreaksTiesByRecencyThenName(t *testing.T) {
	older := testStart.Add(-time.Minute)
	for _, tc := range []struct {
		name           string
		lastDispatched map[string]time.Time
		m4RunningSlots int
		wantIndex      int
	}{
		{name: "oldest dispatch", lastDispatched: map[string]time.Time{"m1": older, "m4": testStart}, wantIndex: 1},
		{name: "never dispatched", lastDispatched: map[string]time.Time{"m1": testStart}, wantIndex: 0},
		{name: "matching timestamps", lastDispatched: map[string]time.Time{"m1": testStart, "m4": testStart}, wantIndex: 1},
		{
			name:           "penalties within tolerance",
			lastDispatched: map[string]time.Time{"m1": testStart, "m4": older},
			m4RunningSlots: 1,
			wantIndex:      0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			machines := []MachineSlot{
				{Name: "m4", Online: true, MaxSlots: 2_000_000_000, RunningSlots: tc.m4RunningSlots},
				{Name: "m1", Online: true, MaxSlots: 2_000_000_000},
			}
			if idx, why := pickMachineSlot(machines, &Task{}, nil, tc.lastDispatched); idx != tc.wantIndex || why != "" {
				t.Fatalf("index=%d reason=%q, want %s", idx, why, machines[tc.wantIndex].Name)
			}
		})
	}
}

func newSchedulerTestQueue(t *testing.T, slots int) *Queue {
	t.Helper()
	q := newTestQueue(t, DefaultQueueConfig())
	if err := q.SetMachines([]MachineSlot{
		{Name: "m1", Online: true, MaxSlots: slots},
		{Name: "m4", Online: true, MaxSlots: slots},
		{Name: "nas", Online: true, MaxSlots: slots},
	}); err != nil {
		t.Fatal(err)
	}
	return q
}

func TestDispatchNextRotatesIdleMachines(t *testing.T) {
	q := newSchedulerTestQueue(t, 1)
	now := testStart
	for _, want := range []string{"m1", "m4", "nas", "m1", "m4", "nas"} {
		task := mustEnqueue(t, q, EnqueueInput{Now: now})
		_, attempts, _, err := q.DispatchNext(1, now)
		if err != nil || len(attempts) != 1 {
			t.Fatalf("dispatch %s: got %d attempts, err=%v", task.ID, len(attempts), err)
		}
		att := attempts[0]
		if att.TaskID != task.ID || att.Machine != want {
			t.Fatalf("dispatched %s to %s, want %s on %s", att.TaskID, att.Machine, task.ID, want)
		}
		if _, err := q.CompleteAttempt(CompleteAttemptInput{
			TaskID: task.ID, FenceToken: att.FenceToken, WorkerID: att.WorkerID,
			Outcome: StateSucceeded, Now: now,
		}); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Minute)
	}
}

func TestDispatchNextUsesSimulatedRecencyWithinBatch(t *testing.T) {
	q := newSchedulerTestQueue(t, 2)
	wantMachines := []string{"m4", "m1", "nas", "m4", "m1", "nas"}
	tasks := []*Task{mustEnqueue(t, q, EnqueueInput{Machine: "m4", Priority: PriorityP0})}
	for len(tasks) < len(wantMachines) {
		tasks = append(tasks, mustEnqueue(t, q, EnqueueInput{}))
	}

	_, attempts, _, err := q.DispatchNext(len(tasks), testStart)
	if err != nil || len(attempts) != len(tasks) {
		t.Fatalf("dispatch batch: got %d attempts, want %d, err=%v", len(attempts), len(tasks), err)
	}
	for i, want := range wantMachines {
		att := attempts[i]
		if att.TaskID != tasks[i].ID || att.Machine != want {
			t.Errorf("dispatched %s to %s, want %s on %s", att.TaskID, att.Machine, tasks[i].ID, want)
		}
	}
}

func TestPlanScheduleUsesAttemptHistory(t *testing.T) {
	q := newSchedulerTestQueue(t, 1)
	task := mustEnqueue(t, q, EnqueueInput{})
	started := testStart.Add(4 * time.Minute)
	q.mu.Lock()
	q.tasks["history"] = &Task{
		ID:    "history",
		State: StateSucceeded,
		Attempts: []Attempt{
			{Machine: "m1", LeasedAt: testStart, StartedAt: &started},
			{Machine: "m1", LeasedAt: testStart.Add(time.Minute)},
			{Machine: "nas", LeasedAt: testStart.Add(2 * time.Minute)},
			{Machine: "m4", LeasedAt: testStart.Add(3 * time.Minute)},
		},
	}
	q.mu.Unlock()

	plan := q.PlanSchedule(testStart.Add(5 * time.Minute))
	if len(plan.AdmittedCandidates) != 1 {
		t.Fatalf("admitted %d tasks, want 1", len(plan.AdmittedCandidates))
	}
	if candidate := plan.AdmittedCandidates[0]; candidate.TaskID != task.ID || candidate.TargetMachine != "nas" {
		t.Fatalf("planned %s on %s, want %s on nas", candidate.TaskID, candidate.TargetMachine, task.ID)
	}
}

func TestScheduleRemembersAllFailedMachines(t *testing.T) {
	q := newTestQueue(t, DefaultQueueConfig())
	if err := q.SetMachines([]MachineSlot{
		{Name: "machine-1", Online: true, MaxSlots: 1},
		{Name: "machine-4", Online: true, MaxSlots: 1},
		{Name: "machine-9", Online: true, MaxSlots: 1},
	}); err != nil {
		t.Fatal(err)
	}
	task := mustEnqueue(t, q, EnqueueInput{})
	now := testStart
	for _, want := range []string{"machine-1", "machine-4", "machine-9"} {
		_, attempts, _, err := q.DispatchNext(1, now)
		if err != nil || len(attempts) != 1 {
			t.Fatalf("dispatch: %v, %v", attempts, err)
		}
		att := attempts[0]
		if att.Machine != want {
			t.Fatalf("attempt %d ran on %s, want %s", att.AttemptNo, att.Machine, want)
		}
		if att.AttemptNo == 3 {
			break
		}
		got, err := q.CompleteAttempt(CompleteAttemptInput{
			TaskID: task.ID, FenceToken: att.FenceToken, WorkerID: att.WorkerID,
			Outcome: StateFailed, ErrorClass: "task_failed", Now: now,
		})
		if err != nil || got.NotBefore == nil {
			t.Fatalf("expected a queued retry, got %+v, %v", got, err)
		}
		now = *got.NotBefore
	}
}
