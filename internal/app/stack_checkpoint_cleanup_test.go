// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package app

import (
	"context"
	"errors"
	"testing"

	vmstack "github.com/NVIDIA/vmctl/internal/stack"
)

func TestForcedStackDownBypassesInterruptedRestoreRecovery(t *testing.T) {
	for _, registered := range []bool{false, true} {
		for _, force := range []bool{false, true} {
			t.Run(fmtStackCleanupCase(registered, force), func(t *testing.T) {
				interrupted := errors.New("checkpoint restore was interrupted")
				reconciled, discovered, down := false, false, false
				s := stackApplication{config: StackServiceConfig{
					Reconcile: func(context.Context) error { reconciled = true; return interrupted },
					DiscoverStackRuntimes: func(_ context.Context, name string) error {
						if name != "lab" {
							t.Fatalf("discovery stack = %q", name)
						}
						discovered = true
						return nil
					},
					DownResolved: func(_ context.Context, _ vmstack.Config, o vmstack.DownOptions) (vmstack.Result, error) {
						down = true
						if o.Force != force {
							t.Fatal("lost force")
						}
						return vmstack.Result{}, nil
					},
					DownRegisteredResolved: func(_ context.Context, _ string, o vmstack.DownOptions) (vmstack.Result, error) {
						down = true
						if o.Force != force {
							t.Fatal("lost force")
						}
						return vmstack.Result{}, nil
					},
				}}
				var err error
				if registered {
					_, err = s.downRegistered(t.Context(), StackTargetRequest{Name: "lab", Force: force})
				} else {
					_, err = s.down(t.Context(), vmstack.Config{Name: "lab"}, vmstack.DownOptions{Force: force})
				}
				if force {
					if err != nil || reconciled || !discovered || !down {
						t.Fatalf("forced cleanup: err=%v reconciled=%v down=%v", err, reconciled, down)
					}
				} else if !errors.Is(err, interrupted) || !reconciled || discovered || down {
					t.Fatalf("normal cleanup: err=%v reconciled=%v down=%v", err, reconciled, down)
				}
			})
		}
	}
}
func fmtStackCleanupCase(registered, force bool) string {
	a, b := "manifest", "normal"
	if registered {
		a = "registered"
	}
	if force {
		b = "force"
	}
	return a + "/" + b
}

func TestForcedStackDownPreservesDiscoveryFailure(t *testing.T) {
	for _, registered := range []bool{false, true} {
		t.Run(fmtStackCleanupCase(registered, true), func(t *testing.T) {
			cause := errors.New("unsafe orphan runtime")
			down := false
			s := stackApplication{config: StackServiceConfig{
				DiscoverStackRuntimes: func(ctx context.Context, name string) error {
					if _, ok := ctx.Deadline(); !ok {
						t.Error("discovery has no reconciliation deadline")
					}
					if name != "lab" {
						t.Fatalf("discovery stack = %q", name)
					}
					return cause
				},
				DownResolved: func(context.Context, vmstack.Config, vmstack.DownOptions) (vmstack.Result, error) {
					down = true
					return vmstack.Result{}, nil
				},
				DownRegisteredResolved: func(context.Context, string, vmstack.DownOptions) (vmstack.Result, error) {
					down = true
					return vmstack.Result{}, nil
				},
			}}
			var err error
			if registered {
				_, err = s.downRegistered(t.Context(), StackTargetRequest{Name: "lab", Force: true})
			} else {
				_, err = s.down(t.Context(), vmstack.Config{Name: "lab"}, vmstack.DownOptions{Force: true})
			}
			if !errors.Is(err, cause) || down {
				t.Fatalf("discovery error bypassed: err=%v down=%v", err, down)
			}
		})
	}
}
