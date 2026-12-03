// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package virsh

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/mediapolicy"
)

type policyDoer func(*http.Request) (*http.Response, error)

func (d policyDoer) Do(r *http.Request) (*http.Response, error) { return d(r) }

func TestPolicyDownloadBoundaries(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	source := &url.URL{Scheme: "http", Host: "fixture.invalid", Path: "/media.iso"}
	for _, declared := range []int64{-1, 4, 5} {
		for _, actual := range []int{4, 5} {
			c := Client{MediaPolicy: mediapolicy.Policy{Schema: mediapolicy.Schema, MaxUploadBytes: 4, ImportTimeoutSeconds: 180},
				HTTPClient: policyDoer(func(*http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: 200, ContentLength: declared, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", actual)))}, nil
				})}
			path, size, digest, err := c.downloadVirtualMedia(context.Background(), source)
			wantOK := actual == 4 && declared != 5
			if (err == nil) != wantOK {
				t.Fatalf("declared=%d actual=%d: %v", declared, actual, err)
			}
			if wantOK {
				if size != 4 || len(digest) != 64 {
					t.Fatal(size, digest)
				}
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}
			files, err := os.ReadDir(os.Getenv("TMPDIR"))
			if err != nil {
				t.Fatal(err)
			}
			if len(files) != 0 {
				t.Fatal("temporary file leaked", files)
			}
		}
	}
}

type policyDialer func(context.Context, uint32, uint32) (net.Conn, error)

func (d policyDialer) DialContext(ctx context.Context, cid, port uint32) (net.Conn, error) {
	return d(ctx, cid, port)
}

func TestPolicySocketUsesRemainingBudget(t *testing.T) {
	for _, stage := range []string{"upload", "reply"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			var workers sync.WaitGroup
			defer workers.Wait()
			c := Client{Deadline: 180 * time.Second, Dialer: policyDialer(func(context.Context, uint32, uint32) (net.Conn, error) {
				client, server := net.Pipe()
				workers.Add(1)
				go func() {
					defer workers.Done()
					defer func() {
						if err := server.Close(); err != nil {
							t.Error(err)
						}
					}()
					if stage == "reply" {
						if _, err := io.Copy(io.Discard, server); err != nil {
							t.Error(err)
						}
					} else {
						<-ctx.Done()
					}
				}()
				return client, nil
			})}
			var body io.Reader
			if stage == "upload" {
				body = strings.NewReader("body")
			}
			start := time.Now()
			_, err := c.sendMediaRequest(ctx, mediaRequest{Version: mediaProtocolVersion, Operation: "create", SizeBytes: 4}, body)
			if err == nil || time.Since(start) > time.Second {
				t.Fatalf("deadline not preserved: %v", err)
			}
		})
	}
}

func TestImportDeadlineReachesCustomHTTPClient(t *testing.T) {
	called := false
	c := Client{MediaPolicy: mediapolicy.Policy{Schema: mediapolicy.Schema, MaxUploadBytes: 8 << 30, ImportTimeoutSeconds: 180},
		HTTPClient: policyDoer(func(r *http.Request) (*http.Response, error) {
			called = true
			end, ok := r.Context().Deadline()
			if !ok || time.Until(end) < 179*time.Second || time.Until(end) > 180*time.Second {
				t.Fatal("configured import budget not propagated")
			}
			return nil, context.Canceled
		})}
	// The attach operation sets one parent deadline before the first network operation.
	path := t.TempDir() + "/media.xml"
	xml := `<disk type="network" device="cdrom"><driver name="qemu" type="raw"/><source protocol="http" name="/media.iso"><host name="fixture.invalid" port="80"/></source><target dev="sdc" bus="sata"/><readonly/><alias name="ua-bmc-mock-vmedia-ConfigCd"/></disk>`
	if err := os.WriteFile(path, []byte(xml), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := c.Run(context.Background(), []string{"attach-device", PowerTargetDomain, path, "--persistent"})
	if err == nil {
		t.Fatal("expected canceled download")
	}
	if !called {
		t.Fatal("HTTP client not called", err)
	}
	if c.requestDeadline() != powerRequestTimeout {
		t.Fatal("non-media deadline changed")
	}
}

func TestCanceledImportStillCleansUpCreatedObject(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	destroyed := make(chan struct{})
	calls := 0
	var workers sync.WaitGroup
	defer workers.Wait()
	// Keep the target record outside TMPDIR, which must hold no leaked download.
	slotsPath := filepath.Join(t.TempDir(), "media-slots.json")
	c := Client{Deadline: time.Second, MediaPolicy: mediapolicy.Default(), MediaSlotsPath: slotsPath, HTTPClient: policyDoer(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, ContentLength: 4, Body: io.NopCloser(strings.NewReader("body"))}, nil
	}), Dialer: policyDialer(func(ctx context.Context, _, _ uint32) (net.Conn, error) {
		calls++
		if calls == 4 {
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) < 4*time.Second || time.Until(deadline) > 5*time.Second {
				t.Errorf("cleanup did not receive its independent five-second budget: %v", time.Until(deadline))
			}
		}
		if calls == 3 {
			cancel()
			return nil, context.Canceled
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		client, server := net.Pipe()
		workers.Add(1)
		go func() {
			defer workers.Done()
			defer func() {
				if err := server.Close(); err != nil {
					t.Error(err)
				}
			}()
			reader := bufio.NewReader(server)
			header, err := reader.ReadBytes('\n')
			var req mediaRequest
			if err != nil {
				t.Error(err)
				return
			}
			if err := json.Unmarshal(header, &req); err != nil {
				t.Error(err)
				return
			}
			response := mediaResponse{Version: mediaProtocolVersion}
			switch req.Operation {
			case "list":
				devices := []mediaDevice{}
				response.Media = &devices
			case "create":
				if _, err := io.CopyN(io.Discard, reader, req.SizeBytes); err != nil {
					t.Error(err)
					return
				}
				response.Device = &mediaDevice{ID: "created"}
			case "destroy":
				if req.MediaID == "created" && ctx.Err() == nil {
					close(destroyed)
				}
			}
			if err := json.NewEncoder(server).Encode(response); err != nil {
				t.Error(err)
			}
		}()
		return client, nil
	})}
	source := &url.URL{Scheme: "http", Host: "fixture.invalid", Path: "/media.iso"}
	if err := c.replaceVirtualMedia(ctx, source, ConfigMediaTarget); err == nil {
		t.Fatal("expected canceled import")
	}
	select {
	case <-destroyed:
	default:
		t.Fatal("created object was not cleaned up")
	}
	files, err := os.ReadDir(os.Getenv("TMPDIR"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatal("temporary download leaked")
	}
}

func TestPolicySocketStopsOnCancellation(t *testing.T) {
	client, server := net.Pipe()
	defer func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := Client{Deadline: 180 * time.Second, Dialer: policyDialer(func(context.Context, uint32, uint32) (net.Conn, error) { return client, nil })}
	result := make(chan error, 1)
	go func() {
		_, err := c.sendMediaRequest(ctx, mediaRequest{Version: mediaProtocolVersion, Operation: "list"}, nil)
		result <- err
	}()
	if _, err := bufio.NewReader(server).ReadBytes('\n'); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("canceled media request succeeded")
		}
	case <-time.After(time.Second):
		if err := server.Close(); err != nil {
			t.Fatal(err)
		}
		<-result
		t.Fatal("canceled media request kept the socket open")
	}
}
