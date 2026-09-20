// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/installermedia"
)

func acceptedStore(t *testing.T, id string) *mediaStore {
	t.Helper()
	store := &mediaStore{root: t.TempDir()}
	if err := store.markAccepted(id); err != nil {
		t.Fatal(err)
	}
	return store
}

func TestInstallationStatusSequenceSurvivesProxyRestart(t *testing.T) {
	id := strings.Repeat("a", 32)
	store := acceptedStore(t, id)
	instance, err := instanceFor("1")
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ phase, requestID, task, boot string }{
		{"installing", id, "Running", "FirmwareUpdateInProgress"},
		{"rebooting", id, "Running", "OsStarting"},
		{"offline", id, "Running", "OsStarting"},
		{"booted", strings.Repeat("b", 32), "Running", "OsStarting"},
		{"booted", id, "Completed", "OsIsRunning"},
		{"failed", id, "Exception", "Invalid"},
	} {
		t.Run(step.phase+step.requestID[:1], func(t *testing.T) {
			// No in-memory completion state survives: restore only the accepted ID.
			p := &proxy{instance: instance, media: &mediaStore{root: store.root},
				resolve: func(mac, link string) (string, error) {
					if link != redfishInterface || (mac != instance.dpuMAC && mac != instance.bmcMAC) {
						t.Fatalf("unexpected neighbor %s on %s", mac, link)
					}
					return "192.168.50.7", nil
				}}
			p.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				body := `{"PowerState":"On"}`
				if r.URL.Path == installermedia.StatusPath {
					if r.URL.Port() != installermedia.StatusPort || r.Header.Get("Authorization") != "" {
						t.Fatal("wrong status endpoint or forwarded Redfish credentials")
					}
					if step.phase == "offline" {
						return nil, errors.New("connection refused during reboot")
					}
					body = `{"request_id":"` + step.requestID + `","phase":"` + step.phase + `"`
					if step.phase == "failed" {
						body += `,"error":"write failed"`
					}
					body += `}`
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			for path, expected := range map[string]string{installTaskPath: step.task, systemPath: step.boot} {
				response := httptest.NewRecorder()
				if err := p.serveHTTP(response, httptest.NewRequest(http.MethodGet, path, nil)); err != nil {
					t.Fatal(err)
				}
				if response.Code != 200 || !strings.Contains(response.Body.String(), `"`+expected+`"`) {
					t.Fatalf("%s: %d %s", path, response.Code, response.Body.String())
				}
				if step.task != "Completed" && strings.Contains(response.Body.String(), `"PercentComplete":100`) {
					t.Fatal("unfinished attempt reported 100%")
				}
			}
		})
	}
}

func TestSlowInstallationNeverCompletesFromElapsedTime(t *testing.T) {
	id := strings.Repeat("c", 32)
	p := &proxy{media: acceptedStore(t, id), resolve: func(_, _ string) (string, error) { return "192.168.50.7", nil }}
	p.client = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"request_id":"` + id + `","phase":"installing"}`))}, nil
	})}
	synctest.Test(t, func(t *testing.T) {
		for range 7 {
			time.Sleep(10 * time.Minute)
			status, err := p.installStatus(context.Background())
			if err != nil || installTask(status)["PercentComplete"] != 0 {
				t.Fatalf("slow installation: %+v, %v", status, err)
			}
		}
	})
}

func TestUnavailableAndInvalidStatusNeverSucceed(t *testing.T) {
	id := strings.Repeat("d", 32)
	for name, body := range map[string]string{
		"bad JSON": `{`, "bad ID": `{"request_id":"bad","phase":"booted"}`,
		"unknown phase": `{"request_id":"` + id + `","phase":"complete"}`,
		"two objects":   `{"request_id":"` + id + `","phase":"booted"}{}`,
		"oversized":     `{"request_id":"` + id + `","phase":"failed","error":"` + strings.Repeat("x", 4096) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			p := &proxy{media: acceptedStore(t, id), resolve: func(_, _ string) (string, error) { return "192.168.50.7", nil },
				client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
				})}}
			if status, err := p.installStatus(context.Background()); err == nil || status.Phase == "booted" {
				t.Fatalf("invalid status accepted: %+v %v", status, err)
			}
		})
	}
	p := &proxy{media: acceptedStore(t, id), resolve: func(_, _ string) (string, error) { return "", errors.New("no neighbor yet") }}
	if status, err := p.installStatus(context.Background()); err != nil || status.Phase != "waiting" {
		t.Fatalf("missing neighbor: %+v %v", status, err)
	}
}

func TestLegacyAcceptanceDoesNotInventCompletion(t *testing.T) {
	store := &mediaStore{root: t.TempDir()}
	if err := os.WriteFile(filepath.Join(store.root, "accepted"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if id, err := store.accepted(); err != nil || id != "" {
		t.Fatalf("legacy acceptance: %q %v", id, err)
	}
}
