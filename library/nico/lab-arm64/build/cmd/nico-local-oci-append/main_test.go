// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestParseImageReference(t *testing.T) {
	t.Parallel()
	reference, err := parseImageReference("localhost:32000/nico/nvmetal-carbide:nico-local")
	if err != nil {
		t.Fatalf("parse image reference: %v", err)
	}
	if reference.Registry != "localhost:32000" || reference.Repository != "nico/nvmetal-carbide" || reference.Reference != "nico-local" {
		t.Fatalf("unexpected parsed reference: %#v", reference)
	}
	for _, invalid := range []string{"nico:latest", "http://registry/nico:latest", "registry/nico@sha256:abc", "registry/nico"} {
		if _, err := parseImageReference(invalid); err == nil {
			t.Fatalf("invalid reference was accepted: %s", invalid)
		}
	}
}

func TestBuildLayerIsDeterministic(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	if err := os.MkdirAll(filepath.Join(directory, "usr/local/bin"), 0o755); err != nil {
		t.Fatalf("create layer directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(directory, "usr/local/bin/tool"), []byte("payload\n"), 0o755); err != nil {
		t.Fatalf("write layer file: %v", err)
	}
	first, err := buildLayer(directory)
	if err != nil {
		t.Fatalf("build first layer: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Remove(first.Path); err != nil && !os.IsNotExist(err) {
			t.Errorf("remove first layer: %v", err)
		}
	})
	second, err := buildLayer(directory)
	if err != nil {
		t.Fatalf("build second layer: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Remove(second.Path); err != nil && !os.IsNotExist(err) {
			t.Errorf("remove second layer: %v", err)
		}
	})
	if first.Digest != second.Digest || first.DiffID != second.DiffID || first.Size != second.Size {
		t.Fatalf("layer is not deterministic: first=%#v second=%#v", first, second)
	}
}

func TestAppendImageLayerReusesSameRepositoryBaseBlobsWithoutDownloadingThem(t *testing.T) {
	t.Parallel()
	baseConfig := []byte(`{"architecture":"amd64","os":"linux","config":{"Labels":{"base":"true"}},"rootfs":{"type":"layers","diff_ids":["sha256:base"]},"history":[]}`)
	baseConfigDescriptor := contentDescriptor("application/vnd.oci.image.config.v1+json", baseConfig)
	baseLayerDigest := "sha256:" + strings.Repeat("a", 64)
	baseManifest := manifestDocument{
		SchemaVersion: 2,
		MediaType:     ociManifestMediaType,
		Config:        baseConfigDescriptor,
		Layers: []descriptor{{
			MediaType: ociLayerMediaType,
			Digest:    baseLayerDigest,
			Size:      123,
		}},
	}
	baseManifestBytes, err := json.Marshal(baseManifest)
	if err != nil {
		t.Fatalf("encode base manifest: %v", err)
	}
	baseManifestDescriptor := contentDescriptor(ociManifestMediaType, baseManifestBytes)
	baseIndex := manifestDocument{
		SchemaVersion: 2,
		MediaType:     ociIndexMediaType,
		Manifests: []descriptor{{
			MediaType: ociManifestMediaType,
			Digest:    baseManifestDescriptor.Digest,
			Size:      baseManifestDescriptor.Size,
			Platform:  &platform{OS: "linux", Architecture: "amd64"},
		}},
	}
	baseIndexBytes, err := json.Marshal(baseIndex)
	if err != nil {
		t.Fatalf("encode base index: %v", err)
	}

	type registryState struct {
		sync.Mutex
		blobs             map[string][]byte
		publishedManifest []byte
		baseLayerGets     int
	}
	state := &registryState{blobs: map[string][]byte{}}
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/v2/base/manifests/tag":
			response.Header().Set("Content-Type", ociIndexMediaType)
			if _, err := response.Write(baseIndexBytes); err != nil {
				t.Errorf("write base index response: %v", err)
			}
		case request.Method == http.MethodGet && request.URL.Path == "/v2/base/manifests/"+baseManifestDescriptor.Digest:
			response.Header().Set("Content-Type", ociManifestMediaType)
			if _, err := response.Write(baseManifestBytes); err != nil {
				t.Errorf("write base manifest response: %v", err)
			}
		case request.Method == http.MethodGet && request.URL.Path == "/v2/base/blobs/"+baseConfigDescriptor.Digest:
			if _, err := response.Write(baseConfig); err != nil {
				t.Errorf("write base config response: %v", err)
			}
		case request.Method == http.MethodGet && request.URL.Path == "/v2/base/blobs/"+baseLayerDigest:
			state.Lock()
			state.baseLayerGets++
			state.Unlock()
			http.Error(response, "base layer must not be downloaded", http.StatusInternalServerError)
		case request.Method == http.MethodHead && strings.HasPrefix(request.URL.Path, "/v2/base/blobs/"):
			response.WriteHeader(http.StatusNotFound)
		case request.Method == http.MethodPost && request.URL.Path == "/v2/base/blobs/uploads/":
			if request.URL.Query().Get("mount") != "" {
				http.Error(response, "same-repository publication must not mount blobs", http.StatusInternalServerError)
				return
			}
			response.Header().Set("Location", "/uploads/next")
			response.WriteHeader(http.StatusAccepted)
		case request.Method == http.MethodPut && request.URL.Path == "/uploads/next":
			body, readErr := io.ReadAll(request.Body)
			if readErr != nil {
				http.Error(response, readErr.Error(), http.StatusInternalServerError)
				return
			}
			state.Lock()
			state.blobs[request.URL.Query().Get("digest")] = body
			state.Unlock()
			response.WriteHeader(http.StatusCreated)
		case request.Method == http.MethodPut && request.URL.Path == "/v2/base/manifests/result":
			body, readErr := io.ReadAll(request.Body)
			if readErr != nil {
				http.Error(response, readErr.Error(), http.StatusInternalServerError)
				return
			}
			state.Lock()
			state.publishedManifest = body
			state.Unlock()
			response.WriteHeader(http.StatusCreated)
		default:
			http.Error(response, fmt.Sprintf("unexpected request: %s %s", request.Method, request.URL.String()), http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	layerDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(layerDir, "usr/local/bin"), 0o755); err != nil {
		t.Fatalf("create test layer directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(layerDir, "usr/local/bin/nico-local-tftpd"), []byte("binary"), 0o755); err != nil {
		t.Fatalf("write test layer file: %v", err)
	}
	registryHost := strings.TrimPrefix(server.URL, "http://")
	registryURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse registry URL: %v", err)
	}
	client := &registryClient{baseURL: registryURL, http: server.Client()}
	err = appendImageLayer(
		context.Background(),
		client,
		imageReference{Registry: registryHost, Repository: "base", Reference: "tag"},
		imageReference{Registry: registryHost, Repository: "base", Reference: "result"},
		layerDir,
		"amd64",
		map[string]string{"io.vm.test": "true"},
	)
	if err != nil {
		t.Fatalf("append image layer: %v", err)
	}

	state.Lock()
	defer state.Unlock()
	if state.baseLayerGets != 0 {
		t.Fatalf("publisher downloaded %d base layers", state.baseLayerGets)
	}
	var published manifestDocument
	if err := json.Unmarshal(state.publishedManifest, &published); err != nil {
		t.Fatalf("decode published manifest: %v", err)
	}
	if len(published.Layers) != 2 || published.Layers[0].Digest != baseLayerDigest {
		t.Fatalf("published manifest does not reuse the base layer: %#v", published.Layers)
	}
	configBody := state.blobs[published.Config.Digest]
	var config map[string]any
	if err := json.Unmarshal(configBody, &config); err != nil {
		t.Fatalf("decode published config: %v", err)
	}
	runtimeConfig := config["config"].(map[string]any)
	labels := runtimeConfig["Labels"].(map[string]any)
	if labels["base"] != "true" || labels["io.vm.test"] != "true" {
		t.Fatalf("published labels are incorrect: %v", labels)
	}
	rootFS := config["rootfs"].(map[string]any)
	diffIDs := rootFS["diff_ids"].([]any)
	if len(diffIDs) != 2 || diffIDs[1] == "" {
		t.Fatalf("published diff IDs are incorrect: %v", diffIDs)
	}
	layerBody := state.blobs[published.Layers[1].Digest]
	assertLayerFile(t, layerBody, "usr/local/bin/nico-local-tftpd", "binary")
}

func TestAppendImageLayerRejectsCrossRepositoryTarget(t *testing.T) {
	t.Parallel()
	err := appendImageLayer(
		context.Background(),
		nil,
		imageReference{Registry: "localhost:32000", Repository: "base", Reference: "tag"},
		imageReference{Registry: "localhost:32000", Repository: "target", Reference: "result"},
		t.TempDir(),
		"amd64",
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "must use the same repository") {
		t.Fatalf("unexpected cross-repository result: %v", err)
	}
}

func TestResolveManifestSelectsRequestedArchitecture(t *testing.T) {
	t.Parallel()
	manifestBody := []byte(`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"digest":"sha256:config"},"layers":[{"digest":"sha256:layer"}]}`)
	manifestDescriptor := contentDescriptor(ociManifestMediaType, manifestBody)
	index := manifestDocument{
		SchemaVersion: 2,
		MediaType:     ociIndexMediaType,
		Manifests: []descriptor{
			{MediaType: ociManifestMediaType, Digest: "sha256:" + strings.Repeat("a", 64), Size: int64(len(manifestBody)), Platform: &platform{OS: "linux", Architecture: "amd64"}},
			{MediaType: ociManifestMediaType, Digest: manifestDescriptor.Digest, Size: manifestDescriptor.Size, Platform: &platform{OS: "linux", Architecture: "arm64"}},
		},
	}
	indexBody, err := json.Marshal(index)
	if err != nil {
		t.Fatalf("encode index: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v2/base/manifests/tag":
			response.Header().Set("Content-Type", ociIndexMediaType)
			if _, err := response.Write(indexBody); err != nil {
				t.Errorf("write index: %v", err)
			}
		case "/v2/base/manifests/" + manifestDescriptor.Digest:
			response.Header().Set("Content-Type", ociManifestMediaType)
			if _, err := response.Write(manifestBody); err != nil {
				t.Errorf("write manifest: %v", err)
			}
		default:
			http.Error(response, "unexpected manifest request", http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse server URL: %v", err)
	}
	client := &registryClient{baseURL: serverURL, http: server.Client()}
	document, err := client.resolveManifest(context.Background(), imageReference{Repository: "base", Reference: "tag"}, "arm64")
	if err != nil {
		t.Fatalf("resolve arm64 manifest: %v", err)
	}
	if document.Config.Digest != "sha256:config" {
		t.Fatalf("selected config digest = %q", document.Config.Digest)
	}
	if _, err := client.resolveManifest(context.Background(), imageReference{Repository: "base", Reference: "tag"}, "s390x"); err == nil || !strings.Contains(err.Error(), "no linux/s390x manifest") {
		t.Fatalf("unexpected missing-platform result: %v", err)
	}
}

func contentDescriptor(mediaType string, content []byte) descriptor {
	hash := sha256.Sum256(content)
	return descriptor{
		MediaType: mediaType,
		Digest:    "sha256:" + hex.EncodeToString(hash[:]),
		Size:      int64(len(content)),
	}
}

func assertLayerFile(t *testing.T, compressed []byte, expectedName, expectedContent string) {
	t.Helper()
	gzipReader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatalf("open compressed layer: %v", err)
	}
	defer func() {
		if err := gzipReader.Close(); err != nil {
			t.Errorf("close compressed layer: %v", err)
		}
	}()
	tarReader := tar.NewReader(gzipReader)
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read layer archive: %v", err)
		}
		if header.Name != expectedName {
			continue
		}
		content, err := io.ReadAll(tarReader)
		if err != nil {
			t.Fatalf("read layer file: %v", err)
		}
		if string(content) != expectedContent {
			t.Fatalf("unexpected layer file content: %q", content)
		}
		return
	}
	t.Fatalf("layer does not contain %s", expectedName)
}
