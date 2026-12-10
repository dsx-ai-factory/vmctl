// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package virsh

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// describeExchange answers describe with endpoint, or as a daemon that
// predates describe when endpoint is nil.
func describeExchange(t *testing.T, endpoint *mediaEndpoint) func(net.Conn) error {
	t.Helper()
	response := mediaResponse{Version: mediaProtocolVersion, Endpoint: endpoint}
	if endpoint == nil {
		response.Error = "BMC virtual media operation is not supported"
	}
	return mediaExchange(t, "describe", response)
}

func TestMediaLimitsCommandReportsTheDaemonLimits(t *testing.T) {
	for _, tc := range []struct {
		name     string
		endpoint *mediaEndpoint
		want     string
	}{
		{name: "older daemon", want: `{"protocol_version":1,"max_upload_bytes":4294967296,"import_timeout_ms":30000}` + "\n"},
		{name: "configured daemon", endpoint: &mediaEndpoint{ProtocolVersion: 1, MaxUploadBytes: 8 << 30, ImportTimeoutMS: 180000},
			want: `{"protocol_version":1,"max_upload_bytes":8589934592,"import_timeout_ms":180000}` + "\n"},
		{name: "above the shim's ceilings", endpoint: &mediaEndpoint{ProtocolVersion: 1, MaxUploadBytes: 16 << 30, ImportTimeoutMS: 2 * 3600000},
			want: `{"protocol_version":1,"max_upload_bytes":8589934592,"import_timeout_ms":1800000}` + "\n"},
		{name: "no limits", endpoint: &mediaEndpoint{ProtocolVersion: 1, MaxUploadBytes: 0, ImportTimeoutMS: 1},
			want: "BMC virtual media describe response is invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dialer := newSequenceDialer(t, describeExchange(t, tc.endpoint))
			output, err := Client{Dialer: dialer}.Run(t.Context(), []string{"--connect", "vm:///system", "media-limits", PowerTargetDomain})
			if err != nil {
				output = err.Error()
			}
			if output != tc.want {
				t.Fatalf("media-limits = %q, want %q", output, tc.want)
			}
			dialer.wait()
		})
	}
}

// countingDialer counts every dial, including those sequenceDialer refuses.
type countingDialer struct {
	*sequenceDialer
	dials int
}

func (d *countingDialer) DialContext(ctx context.Context, cid, port uint32) (net.Conn, error) {
	d.dials++
	return d.sequenceDialer.DialContext(ctx, cid, port)
}

// A describe that gets no answer is tried once more before the insert stops.
func TestDescribeIsTriedTwice(t *testing.T) {
	hangUp := func(net.Conn) error { return nil }
	limits := `{"protocol_version":1,"max_upload_bytes":8589934592,"import_timeout_ms":180000}` + "\n"
	for _, tc := range []struct {
		name     string
		attempts []func(net.Conn) error
		want     string
	}{
		{name: "second answers", attempts: []func(net.Conn) error{hangUp, describeExchange(t, &mediaEndpoint{ProtocolVersion: 1, MaxUploadBytes: 8 << 30, ImportTimeoutMS: 180000})}, want: limits},
		{name: "neither answers", attempts: []func(net.Conn) error{hangUp, hangUp}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dialer := &countingDialer{sequenceDialer: newSequenceDialer(t, tc.attempts...)}
			output, err := Client{Dialer: dialer}.Run(t.Context(), []string{"--connect", "vm:///system", "media-limits", PowerTargetDomain})
			if dialer.dials != len(tc.attempts) {
				t.Fatalf("describe dialed the daemon %d times, want %d", dialer.dials, len(tc.attempts))
			}
			if tc.want == "" {
				if err == nil {
					t.Fatalf("media-limits = %q, want an error", output)
				}
			} else if err != nil || output != tc.want {
				t.Fatalf("media-limits = %q, %v, want %q", output, err, tc.want)
			}
			dialer.wait()
		})
	}
}

// Only an older daemon's unknown-operation reply falls back to the defaults.
// Any other describe refusal stops the import before it downloads anything.
func TestOtherDescribeErrorsStopTheImport(t *testing.T) {
	for _, reason := range []string{"BMC virtual media protocol version is not supported", "BMC peer is not authorized to control a machine"} {
		t.Run(reason, func(t *testing.T) {
			dialer := newSequenceDialer(t, mediaExchange(t, "describe", mediaResponse{Version: mediaProtocolVersion, Error: reason}))
			client := Client{Dialer: dialer, MediaSlotsPath: testMediaSlots(t), HTTPClient: httpDoerFunc(func(*http.Request) (*http.Response, error) {
				t.Error("the import downloaded after a describe refusal")
				return nil, errors.New("unexpected download")
			})}
			_, err := client.Run(t.Context(), []string{"attach-device", PowerTargetDomain, writeMediaXML(t, OSMediaTarget, true), "--persistent"})
			if want := "BMC virtual media request was rejected\n  daemon response: " + reason; err == nil || err.Error() != want {
				t.Fatalf("attach-device = %v, want %q", err, want)
			}
			dialer.wait()
		})
	}
}

// Both insert forms spend one daemon-reported budget on download, upload and insert.
func TestImportBudgetCoversBothInsertForms(t *testing.T) {
	for _, arguments := range [][]string{
		{"attach-device", PowerTargetDomain, "", "--persistent"},
		{"update-device", PowerTargetDomain, "", "--live", "--config"},
	} {
		t.Run(arguments[0], func(t *testing.T) {
			arguments[2] = writeMediaXML(t, OSMediaTarget, true)
			dialer := newSequenceDialer(t, describeExchange(t, &mediaEndpoint{ProtocolVersion: 1, MaxUploadBytes: 8 << 30, ImportTimeoutMS: 180000}))
			client := Client{Dialer: dialer, MediaSlotsPath: testMediaSlots(t), HTTPClient: httpDoerFunc(func(r *http.Request) (*http.Response, error) {
				end, ok := r.Context().Deadline()
				if !ok || time.Until(end) < 170*time.Second || time.Until(end) > 180*time.Second {
					t.Errorf("download deadline in %v, want the 180-second import budget", time.Until(end))
				}
				return nil, errors.New("stop after the download deadline check")
			})}
			if _, err := client.Run(t.Context(), arguments); err == nil {
				t.Fatal("expected the stopped download to fail the import")
			}
			dialer.wait()
		})
	}
}

func TestImportBudgetExpiryIsNamed(t *testing.T) {
	dialer := newSequenceDialer(t, describeExchange(t, &mediaEndpoint{ProtocolVersion: 1, MaxUploadBytes: 4 << 30, ImportTimeoutMS: 50}))
	client := Client{Dialer: dialer, MediaSlotsPath: testMediaSlots(t), HTTPClient: httpDoerFunc(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	_, err := client.Run(t.Context(), []string{"update-device", PowerTargetDomain, writeMediaXML(t, OSMediaTarget, true), "--config"})
	const want = "BMC virtual media import budget expired\n  import budget: 50ms\n  setting: timeouts.virtual-media-import\n  system error:\n    BMC virtual media cannot be downloaded\n      system error: context deadline exceeded"
	if err == nil || err.Error() != want || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run error = %q, want %q", err, want)
	}
	dialer.wait()
}

// An image above the daemon's limit is refused before the drive's medium is
// listed or removed, so the drive keeps it.
func TestOversizedImageKeepsTheCurrentMedium(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	dialer := newSequenceDialer(t, describeExchange(t, &mediaEndpoint{ProtocolVersion: 1, MaxUploadBytes: 4, ImportTimeoutMS: 30000}))
	client := Client{Dialer: dialer, MediaSlotsPath: testMediaSlots(t), HTTPClient: httpDoerFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, ContentLength: -1, Body: io.NopCloser(strings.NewReader("12345"))}, nil
	})}
	_, err := client.Run(t.Context(), []string{"attach-device", PowerTargetDomain, writeMediaXML(t, OSMediaTarget, true), "--persistent"})
	const want = "BMC virtual media is too large\n  upload limit: 4 bytes\n  received size: more than 4 bytes\n  hint: raise virtual-media.max-upload-mib in the host project's .vm.cfg; this adapter applies at most 8192 MiB"
	if err == nil || err.Error() != want {
		t.Fatalf("Run error = %q, want %q", err, want)
	}
	dialer.wait()
	if files, err := os.ReadDir(os.Getenv("TMPDIR")); err != nil || len(files) != 0 {
		t.Fatalf("temporary download leaked: %v %v", files, err)
	}
}

// A create whose reply is lost leaves its outcome unknown. The shim must not
// guess which medium it made: an identical upload from another client would
// match, so nothing is listed or destroyed afterwards.
func TestLostCreateReplyDestroysNothing(t *testing.T) {
	content := "installer"
	digest := sha256.Sum256([]byte(content))
	identical := mediaDevice{ID: "other-client", SHA256: hex.EncodeToString(digest[:]), SizeBytes: int64(len(content))}
	sequence := newSequenceDialer(t,
		describeExchange(t, nil),
		mediaExchange(t, "list", mediaResponse{Version: mediaProtocolVersion, Media: mediaDevices(identical)}),
		mediaCreateExchange(nil),
	)
	dials := 0
	client := Client{MediaSlotsPath: testMediaSlots(t),
		Dialer: mediaDialer(func(ctx context.Context, cid, port uint32) (net.Conn, error) {
			dials++
			return sequence.DialContext(ctx, cid, port)
		}),
		HTTPClient: httpDoerFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, ContentLength: int64(len(content)), Body: io.NopCloser(strings.NewReader(content))}, nil
		}),
	}
	if _, err := client.Run(t.Context(), []string{"attach-device", PowerTargetDomain, writeMediaXML(t, OSMediaTarget, true), "--persistent"}); err == nil {
		t.Fatal("a create without a reply succeeded")
	}
	sequence.wait()
	if dials != 3 {
		t.Fatalf("the shim sent %d daemon requests after the lost create reply, want none", dials-3)
	}
}

func TestDownloadStopsAtTheDaemonLimit(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	source := &url.URL{Scheme: "http", Host: "fixture.invalid", Path: "/media.iso"}
	for _, declared := range []int64{-1, 4, 5} {
		for _, actual := range []int{4, 5} {
			c := Client{HTTPClient: httpDoerFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 200, ContentLength: declared, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", actual)))}, nil
			})}
			path, size, digest, err := c.downloadVirtualMedia(context.Background(), source, 4)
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

type mediaDialer func(context.Context, uint32, uint32) (net.Conn, error)

func (d mediaDialer) DialContext(ctx context.Context, cid, port uint32) (net.Conn, error) {
	return d(ctx, cid, port)
}

func TestMediaSocketUsesRemainingBudget(t *testing.T) {
	for _, stage := range []string{"upload", "reply"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			var workers sync.WaitGroup
			defer workers.Wait()
			c := Client{Deadline: 180 * time.Second, Dialer: mediaDialer(func(context.Context, uint32, uint32) (net.Conn, error) {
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

func TestCanceledImportStillCleansUpCreatedObject(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dialer := newSequenceDialer(t,
		mediaExchange(t, "list", mediaResponse{Version: mediaProtocolVersion, Media: mediaDevices()}),
		mediaCreateExchange(&mediaResponse{Version: mediaProtocolVersion, Device: &mediaDevice{ID: "created"}}),
		mediaExchangeWithID(t, "destroy", "created", mediaResponse{Version: mediaProtocolVersion}),
	)
	calls := 0
	// The target record stays outside TMPDIR, which must hold no leaked download.
	c := Client{Deadline: time.Second, MediaSlotsPath: testMediaSlots(t), HTTPClient: httpDoerFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, ContentLength: 4, Body: io.NopCloser(strings.NewReader("body"))}, nil
	}), Dialer: mediaDialer(func(ctx context.Context, cid, port uint32) (net.Conn, error) {
		calls++
		switch calls {
		case 3: // The insert: cancel the import.
			cancel()
			return nil, context.Canceled
		case 4: // The destroy runs on its own live five-second budget.
			deadline, ok := ctx.Deadline()
			if !ok || ctx.Err() != nil || time.Until(deadline) < 4*time.Second || time.Until(deadline) > 5*time.Second {
				t.Errorf("cleanup did not receive its independent five-second budget: %v %v", time.Until(deadline), ctx.Err())
			}
		}
		return dialer.DialContext(ctx, cid, port)
	})}
	source := &url.URL{Scheme: "http", Host: "fixture.invalid", Path: "/media.iso"}
	if err := c.replaceVirtualMedia(ctx, source, ConfigMediaTarget, 4<<30); err == nil {
		t.Fatal("expected canceled import")
	}
	dialer.wait()
	files, err := os.ReadDir(os.Getenv("TMPDIR"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Fatal("temporary download leaked")
	}
}

func TestMediaSocketStopsOnCancellation(t *testing.T) {
	client, server := net.Pipe()
	defer func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := Client{Deadline: 180 * time.Second, Dialer: mediaDialer(func(context.Context, uint32, uint32) (net.Conn, error) { return client, nil })}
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
