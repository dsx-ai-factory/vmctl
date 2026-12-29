// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package equipmentbridge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/NVIDIA/vmctl/internal/domain"
)

type testPower struct {
	m       domain.Machine
	actions []string
	err     error
	ignore  bool
}

func (p *testPower) Inspect(context.Context, string) (domain.Machine, error) { return p.m, nil }
func (p *testPower) Apply(_ context.Context, id, action string) error {
	p.actions = append(p.actions, id+" "+action)
	if p.err != nil || p.ignore {
		return p.err
	}
	switch action {
	case "On", "PowerCycle", "ForceRestart":
		p.m.State = domain.MachineRunning
		p.m.Runtime = &domain.Runtime{Phase: domain.RuntimeRunning, BootID: fmt.Sprint(len(p.actions))}
	case "GracefulShutdown", "ForceOff":
		p.m.State = domain.MachineStopped
		p.m.Runtime = nil
	default:
		return errors.New("unexpected action")
	}
	return nil
}

func testBridge() (*bridge, *testPower) {
	p := &testPower{m: domain.Machine{ID: "bound", Name: "demo", State: domain.MachineStopped}}
	return &bridge{machine: p.m.ID, device: "dpu0", power: p, replies: make(map[key]receipt)}, p
}

func mutation(id, code int) []byte {
	return []byte(fmt.Sprintf(`{"v":1,"source":"client","id":%d,"op":"mutate","path":"board.dpu0.card.ctrl_bank.COMMAND","value":%d}`, id, code))
}

func TestPowerTransitionsAndReadback(t *testing.T) {
	b, p := testBridge()
	for i, step := range []struct {
		code  int
		state uint64
	}{
		{11, 0}, {11, 0}, {7, 0}, {3, 0}, {8, 32}, {10, 32}, {11, 0}, {10, 32},
	} {
		reply := b.handle(t.Context(), mutation(i*2, step.code))
		if !reply.OK || reply.ID != uint64(i*2) {
			t.Fatalf("step %d: %+v", i, reply.Error)
		}
		frame := fmt.Sprintf(`{"v":1,"id":%d,"source":"client","op":"get","path":"board.dpu0.card.grace_bank.STATUS"}`, i*2+1)
		got := b.handle(t.Context(), []byte(frame))
		if !got.OK || got.Value == nil || *got.Value != step.state {
			t.Fatalf("step %d: status %+v", i, got)
		}
	}
	if got := strings.Join(p.actions, ","); got != "bound On,bound ForceRestart,bound PowerCycle,bound GracefulShutdown,bound On,bound ForceOff" {
		t.Fatal(got)
	}
}

func TestCardIdentityDuringPowerTransition(t *testing.T) {
	b, p := testBridge()
	p.m.Runtime = &domain.Runtime{Phase: domain.RuntimeCleaning}
	id := b.handle(t.Context(), []byte(`{"v":1,"id":0,"source":"client","op":"get","path":"board.dpu0.card.grace_bank.ID"}`))
	if !id.OK || id.Value == nil || *id.Value != cardID {
		t.Fatalf("identity during transition: %+v", id)
	}
	status := b.handle(t.Context(), []byte(`{"v":1,"id":1,"source":"client","op":"get","path":"board.dpu0.card.grace_bank.STATUS"}`))
	if status.OK || status.Error == nil || status.Error.Code != "busy" || len(p.actions) != 0 {
		t.Fatalf("status during transition: %+v, actions: %v", status, p.actions)
	}
}

func TestDuplicateRestartOnlyAppliesOnce(t *testing.T) {
	b, p := testBridge()
	ctx := t.Context()
	if !b.handle(ctx, mutation(1, 11)).OK {
		t.Fatal("start failed")
	}
	var group sync.WaitGroup
	for range 12 {
		group.Go(func() {
			if !b.handle(ctx, mutation(2, 7)).OK {
				t.Error("restart failed")
			}
		})
	}
	group.Wait()
	if r := b.handle(ctx, mutation(2, 10)); r.OK || r.Error.Code != "invalid_value" {
		t.Fatal("conflicting reuse allowed")
	}
	if got := strings.Join(p.actions, ","); got != "bound On,bound ForceRestart" {
		t.Fatal(got)
	}
	if r := b.handle(ctx, []byte(strings.Replace(string(mutation(2, 7)), "client", "next", 1))); !r.OK || len(p.actions) != 3 {
		t.Fatal("distinct session was deduplicated")
	}
}

func TestPowerRetryAfterBusy(t *testing.T) {
	b, p := testBridge()
	p.m.Runtime = &domain.Runtime{Phase: domain.RuntimeCleaning}
	for range 2 {
		r := b.handle(t.Context(), mutation(1, 11))
		if r.OK || r.Error == nil || r.Error.Code != "busy" || len(p.actions) != 0 {
			t.Fatalf("expected the original busy reply: %+v, actions: %v", r, p.actions)
		}
		p.m.Runtime = nil
	}
	if !b.handle(t.Context(), mutation(2, 11)).OK || len(p.actions) != 1 {
		t.Fatalf("new request after settling: %v", p.actions)
	}
}

func TestPollingPreservesPowerAndReplay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, p := testBridge()
		status := func(id int) response {
			return b.handle(t.Context(), []byte(fmt.Sprintf(`{"v":1,"id":%d,"source":"client","op":"get","path":"board.dpu0.card.grace_bank.STATUS"}`, id)))
		}
		if r := status(0); !r.OK || r.Value == nil || *r.Value != powerOff {
			t.Fatalf("initial status: %+v", r)
		}
		if !b.handle(t.Context(), mutation(1, 11)).OK || !b.handle(t.Context(), mutation(2, 7)).OK {
			t.Fatal("initial start or restart failed")
		}
		// Pass the previous 65,536-request cutoff at InfraSim's polling interval.
		for id := 3; id < 65540; id++ {
			time.Sleep(100 * time.Millisecond)
			if r := status(id); !r.OK || r.Value == nil || *r.Value != powerOn {
				t.Fatalf("status %d: %+v", id, r)
			}
		}
		if r := status(0); !r.OK || r.Value == nil || *r.Value != powerOff {
			t.Fatalf("replayed read lost its original value: %+v", r)
		}
		if !b.handle(t.Context(), mutation(2, 7)).OK || len(p.actions) != 2 {
			t.Fatalf("replayed restart ran again: %v", p.actions)
		}
		if !b.handle(t.Context(), mutation(65540, 7)).OK || len(p.actions) != 3 {
			t.Fatalf("new restart did not run: %v", p.actions)
		}
	})
}

func TestPacingAllowsReplayAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, p := testBridge()
		start := time.Now()
		for i := range requestBurst {
			if !b.handle(t.Context(), mutation(i, 11)).OK {
				t.Fatal("initial burst failed")
			}
		}
		if !b.handle(t.Context(), mutation(0, 11)).OK || time.Since(start) != 0 {
			t.Fatal("replay consumed a new slot")
		}
		if !b.handle(t.Context(), mutation(requestBurst, 7)).OK || time.Since(start) != requestInterval {
			t.Fatalf("new request was not paced: %s", time.Since(start))
		}
		ctx, cancel := context.WithTimeout(t.Context(), requestInterval/2)
		defer cancel()
		r := b.handle(ctx, mutation(requestBurst+1, 7))
		if r.OK || len(p.actions) != 2 || ctx.Err() != context.DeadlineExceeded {
			t.Fatalf("power change after cancellation: %+v, actions %v", r, p.actions)
		}
	})
}

func TestPowerRefusesUnverifiedTransitions(t *testing.T) {
	for _, tt := range []struct {
		name    string
		prepare func(*testPower)
		code    int
		want    string
		calls   int
	}{
		{"replaced", func(p *testPower) { p.m.ID = "replacement" }, 11, "unavailable", 0},
		{"running without runtime", func(p *testPower) { p.m.State = domain.MachineRunning }, 11, "busy", 0},
		{"running but cleaning", func(p *testPower) {
			p.m.State = domain.MachineRunning
			p.m.Runtime = &domain.Runtime{Phase: domain.RuntimeCleaning}
		}, 11, "busy", 0},
		{"transient", func(p *testPower) { p.m.Runtime = &domain.Runtime{Phase: domain.RuntimeCleaning} }, 11, "busy", 0},
		{"stopped restart", func(*testPower) {}, 7, "busy", 0},
		{"stale start", func(p *testPower) { p.ignore = true }, 11, "unavailable", 1},
		{"stale reset", func(p *testPower) {
			p.ignore = true
			p.m.State = domain.MachineRunning
			p.m.Runtime = &domain.Runtime{Phase: domain.RuntimeRunning, BootID: "old"}
		}, 7, "unavailable", 1},
		{"operation error", func(p *testPower) { p.err = errors.New("local failure") }, 11, "unavailable", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b, p := testBridge()
			tt.prepare(p)
			for range 2 {
				r := b.handle(t.Context(), mutation(0, tt.code))
				if r.OK || r.Error == nil || r.Error.Code != tt.want {
					t.Fatalf("unexpected reply: %+v", r)
				}
			}
			if len(p.actions) != tt.calls {
				t.Fatalf("calls: %v", p.actions)
			}
		})
	}
}

func TestPinRequiresExactIdentity(t *testing.T) {
	_, p := testBridge()
	for _, tt := range []struct{ device, target, want string }{
		{"dpu0", "bou", "EquipmentBridge requires an exact machine name or full ID"},
		{"bad.name", "demo", "EquipmentBridge device name must contain 1 to 128 letters, digits, underscores or hyphens"},
	} {
		if err := Serve(t.Context(), privatePath(t), tt.device, tt.target, p); err == nil || err.Error() != tt.want {
			t.Fatalf("got %v, want %q", err, tt.want)
		}
	}
}

func TestUppercaseID(t *testing.T) {
	_, p := testBridge()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := Serve(ctx, privatePath(t), "dpu0", "BOUND", p); err != nil {
		t.Fatal(err)
	}
}
