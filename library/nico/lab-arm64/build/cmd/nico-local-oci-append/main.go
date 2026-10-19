// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	ociIndexMediaType       = "application/vnd.oci.image.index.v1+json"
	ociManifestMediaType    = "application/vnd.oci.image.manifest.v1+json"
	ociLayerMediaType       = "application/vnd.oci.image.layer.v1.tar+gzip"
	dockerIndexMediaType    = "application/vnd.docker.distribution.manifest.list.v2+json"
	dockerManifestMediaType = "application/vnd.docker.distribution.manifest.v2+json"
	dockerLayerMediaType    = "application/vnd.docker.image.rootfs.diff.tar.gzip"
	manifestAccept          = ociIndexMediaType + ", " + ociManifestMediaType + ", " + dockerIndexMediaType + ", " + dockerManifestMediaType
	maximumMetadataBytes    = 16 << 20
)

type imageReference struct {
	Registry   string
	Repository string
	Reference  string
}

type platform struct {
	Architecture string `json:"architecture"`
	OS           string `json:"os"`
}

type descriptor struct {
	MediaType   string            `json:"mediaType"`
	Digest      string            `json:"digest"`
	Size        int64             `json:"size"`
	Platform    *platform         `json:"platform,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

type manifestDocument struct {
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType,omitempty"`
	ArtifactType  string            `json:"artifactType,omitempty"`
	Config        descriptor        `json:"config,omitempty"`
	Layers        []descriptor      `json:"layers,omitempty"`
	Manifests     []descriptor      `json:"manifests,omitempty"`
	Subject       *descriptor       `json:"subject,omitempty"`
	Annotations   map[string]string `json:"annotations,omitempty"`
}

type layerArtifact struct {
	Path   string
	Digest string
	DiffID string
	Size   int64
}

type labelValues map[string]string

func (values *labelValues) String() string {
	if values == nil {
		return ""
	}
	return fmt.Sprint(map[string]string(*values))
}

func (values *labelValues) Set(value string) error {
	key, labelValue, ok := strings.Cut(value, "=")
	if !ok || key == "" || strings.ContainsAny(key, "\r\n") || strings.ContainsAny(labelValue, "\r\n") {
		return fmt.Errorf("label must be KEY=VALUE without newlines: %q", value)
	}
	if *values == nil {
		*values = labelValues{}
	}
	(*values)[key] = labelValue
	return nil
}

type registryClient struct {
	baseURL *url.URL
	http    *http.Client
}

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		_, writeErr := fmt.Fprintf(os.Stderr, "nico-local OCI image could not be published\n  system error: %v\n", err)
		if writeErr != nil {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("nico-local-oci-append", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	baseImage := flags.String("base-image", "", "base image in the local registry")
	targetImage := flags.String("target-image", "", "target image in the local registry")
	layerDir := flags.String("layer-dir", "", "directory whose contents become the appended layer")
	architecture := flags.String("architecture", runtime.GOARCH, "linux image architecture to select")
	var labels labelValues
	flags.Var(&labels, "label", "image label in KEY=VALUE form; may be repeated")
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("parse arguments: %w", err)
	}
	if flags.NArg() != 0 || *baseImage == "" || *targetImage == "" || *layerDir == "" {
		return errors.New("usage: nico-local-oci-append --base-image IMAGE --target-image IMAGE --layer-dir DIRECTORY [--architecture amd64|arm64] [--label KEY=VALUE]")
	}
	if *architecture != "amd64" && *architecture != "arm64" {
		return fmt.Errorf("architecture must be amd64 or arm64: %s", *architecture)
	}

	base, err := parseImageReference(*baseImage)
	if err != nil {
		return fmt.Errorf("parse base image: %w", err)
	}
	target, err := parseImageReference(*targetImage)
	if err != nil {
		return fmt.Errorf("parse target image: %w", err)
	}
	if base.Registry != target.Registry {
		return fmt.Errorf("base and target images must use the same registry: %s != %s", base.Registry, target.Registry)
	}
	info, err := os.Stat(*layerDir)
	if err != nil {
		return fmt.Errorf("inspect layer directory %s: %w", *layerDir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("layer path is not a directory: %s", *layerDir)
	}

	registryURL, err := url.Parse("http://" + base.Registry)
	if err != nil {
		return fmt.Errorf("construct registry URL: %w", err)
	}
	client := &registryClient{
		baseURL: registryURL,
		http:    &http.Client{Timeout: 15 * time.Minute},
	}
	if err := appendImageLayer(ctx, client, base, target, *layerDir, *architecture, labels); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(stdout, *targetImage); err != nil {
		return fmt.Errorf("write published image reference: %w", err)
	}
	return nil
}

func parseImageReference(value string) (imageReference, error) {
	if value == "" || strings.Contains(value, "://") || strings.ContainsAny(value, "\r\n@") {
		return imageReference{}, fmt.Errorf("unsupported image reference %q", value)
	}
	slash := strings.IndexByte(value, '/')
	if slash <= 0 || slash == len(value)-1 {
		return imageReference{}, fmt.Errorf("image reference must include an explicit registry and repository: %q", value)
	}
	registry := value[:slash]
	repositoryAndTag := value[slash+1:]
	colon := strings.LastIndexByte(repositoryAndTag, ':')
	if colon <= 0 || colon == len(repositoryAndTag)-1 {
		return imageReference{}, fmt.Errorf("image reference must include a tag: %q", value)
	}
	repository := repositoryAndTag[:colon]
	reference := repositoryAndTag[colon+1:]
	if strings.Contains(repository, "..") || strings.Contains(repository, "//") || strings.HasPrefix(repository, "/") || strings.HasSuffix(repository, "/") {
		return imageReference{}, fmt.Errorf("image repository is invalid: %q", repository)
	}
	for _, part := range []string{registry, repository, reference} {
		if part == "" || strings.ContainsAny(part, " ?#\\") {
			return imageReference{}, fmt.Errorf("image reference contains an invalid component: %q", value)
		}
	}
	return imageReference{Registry: registry, Repository: repository, Reference: reference}, nil
}

func appendImageLayer(ctx context.Context, client *registryClient, base, target imageReference, layerDir, architecture string, labels map[string]string) error {
	if base.Repository != target.Repository {
		return fmt.Errorf("base and target images must use the same repository: %s != %s", base.Repository, target.Repository)
	}
	baseManifest, err := client.resolveManifest(ctx, base, architecture)
	if err != nil {
		return fmt.Errorf("resolve base image manifest: %w", err)
	}
	if baseManifest.SchemaVersion != 2 || baseManifest.Config.Digest == "" || len(baseManifest.Layers) == 0 {
		return errors.New("base image does not contain a runnable schema-2 manifest")
	}

	baseConfig, err := client.getBlob(ctx, base.Repository, baseManifest.Config)
	if err != nil {
		return fmt.Errorf("read base image config: %w", err)
	}
	layer, err := buildLayer(layerDir)
	if err != nil {
		return fmt.Errorf("build appended OCI layer: %w", err)
	}

	operationErr := func() error {
		updatedConfig, err := updateImageConfig(baseConfig, layer.DiffID, labels)
		if err != nil {
			return fmt.Errorf("update image config: %w", err)
		}
		configFile, configDescriptor, err := writeConfigBlob(updatedConfig, baseManifest.Config.MediaType)
		if err != nil {
			return err
		}
		publishErr := func() error {
			if err := client.uploadBlob(ctx, target.Repository, configDescriptor, configFile); err != nil {
				return fmt.Errorf("upload image config: %w", err)
			}
			layerMediaType := ociLayerMediaType
			if baseManifest.MediaType == dockerManifestMediaType {
				layerMediaType = dockerLayerMediaType
			}
			layerDescriptor := descriptor{MediaType: layerMediaType, Digest: layer.Digest, Size: layer.Size}
			if err := client.uploadBlob(ctx, target.Repository, layerDescriptor, layer.Path); err != nil {
				return fmt.Errorf("upload appended layer: %w", err)
			}

			baseManifest.Config = configDescriptor
			baseManifest.Layers = append(baseManifest.Layers, layerDescriptor)
			baseManifest.Manifests = nil
			manifestBytes, err := json.Marshal(baseManifest)
			if err != nil {
				return fmt.Errorf("encode target manifest: %w", err)
			}
			if err := client.putManifest(ctx, target.Repository, target.Reference, baseManifest.MediaType, manifestBytes); err != nil {
				return fmt.Errorf("publish target manifest: %w", err)
			}
			return nil
		}()
		removeConfigErr := os.Remove(configFile)
		if removeConfigErr != nil && !errors.Is(removeConfigErr, os.ErrNotExist) {
			removeConfigErr = fmt.Errorf("remove temporary config blob: %w", removeConfigErr)
		} else {
			removeConfigErr = nil
		}
		return errors.Join(publishErr, removeConfigErr)
	}()

	removeErr := os.Remove(layer.Path)
	if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
		removeErr = fmt.Errorf("remove temporary layer blob: %w", removeErr)
	} else {
		removeErr = nil
	}
	return errors.Join(operationErr, removeErr)
}

func (client *registryClient) resolveManifest(ctx context.Context, image imageReference, architecture string) (manifestDocument, error) {
	document, _, err := client.getManifest(ctx, image.Repository, image.Reference)
	if err != nil {
		return manifestDocument{}, err
	}
	if document.MediaType != ociIndexMediaType && document.MediaType != dockerIndexMediaType && len(document.Manifests) == 0 {
		return document, nil
	}

	var selected *descriptor
	for index := range document.Manifests {
		candidate := &document.Manifests[index]
		if candidate.Platform != nil && candidate.Platform.OS == "linux" && candidate.Platform.Architecture == architecture {
			selected = candidate
			break
		}
	}
	if selected == nil {
		return manifestDocument{}, fmt.Errorf("base image index has no linux/%s manifest", architecture)
	}
	selectedDocument, body, err := client.getManifest(ctx, image.Repository, selected.Digest)
	if err != nil {
		return manifestDocument{}, err
	}
	if err := verifyContent(body, selected.Digest, selected.Size); err != nil {
		return manifestDocument{}, fmt.Errorf("verify selected manifest: %w", err)
	}
	return selectedDocument, nil
}

func (client *registryClient) getManifest(ctx context.Context, repository, reference string) (manifestDocument, []byte, error) {
	requestURL := client.registryPath("v2", repository, "manifests", reference)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return manifestDocument{}, nil, fmt.Errorf("create manifest request: %w", err)
	}
	req.Header.Set("Accept", manifestAccept)
	response, err := client.http.Do(req)
	if err != nil {
		return manifestDocument{}, nil, fmt.Errorf("get manifest: %w", err)
	}
	body, err := readResponse(response, http.StatusOK, maximumMetadataBytes)
	if err != nil {
		return manifestDocument{}, nil, err
	}
	var document manifestDocument
	if err := json.Unmarshal(body, &document); err != nil {
		return manifestDocument{}, nil, fmt.Errorf("decode manifest: %w", err)
	}
	return document, body, nil
}

func (client *registryClient) getBlob(ctx context.Context, repository string, blob descriptor) ([]byte, error) {
	requestURL := client.registryPath("v2", repository, "blobs", blob.Digest)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create blob request: %w", err)
	}
	response, err := client.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("get blob: %w", err)
	}
	body, err := readResponse(response, http.StatusOK, maximumMetadataBytes)
	if err != nil {
		return nil, err
	}
	if err := verifyContent(body, blob.Digest, blob.Size); err != nil {
		return nil, err
	}
	return body, nil
}

func (client *registryClient) blobExists(ctx context.Context, repository, digest string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, client.registryPath("v2", repository, "blobs", digest), nil)
	if err != nil {
		return false, fmt.Errorf("create blob existence request: %w", err)
	}
	response, err := client.http.Do(req)
	if err != nil {
		return false, fmt.Errorf("check blob existence: %w", err)
	}
	status := response.StatusCode
	_, closeErr := readAndClose(response, maximumMetadataBytes)
	if closeErr != nil {
		return false, closeErr
	}
	switch status {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	default:
		return false, fmt.Errorf("registry returned %s while checking blob %s", http.StatusText(status), digest)
	}
}

func (client *registryClient) uploadBlob(ctx context.Context, repository string, blob descriptor, path string) error {
	exists, err := client.blobExists(ctx, repository, blob.Digest)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}

	uploadStartURL := client.registryPath("v2", repository, "blobs", "uploads") + "/"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadStartURL, nil)
	if err != nil {
		return fmt.Errorf("create blob upload request: %w", err)
	}
	response, err := client.http.Do(req)
	if err != nil {
		return fmt.Errorf("start blob upload: %w", err)
	}
	location := response.Header.Get("Location")
	status := response.StatusCode
	body, readErr := readAndClose(response, maximumMetadataBytes)
	if readErr != nil {
		return readErr
	}
	if status != http.StatusAccepted || location == "" {
		return fmt.Errorf("registry could not start blob upload (%s): %s", http.StatusText(status), strings.TrimSpace(string(body)))
	}
	uploadURL, err := client.resolveLocation(location)
	if err != nil {
		return err
	}
	query := uploadURL.Query()
	query.Set("digest", blob.Digest)
	uploadURL.RawQuery = query.Encode()

	file, err := openRootedFile(path)
	if err != nil {
		return fmt.Errorf("open blob %s: %w", path, err)
	}
	req, err = http.NewRequestWithContext(ctx, http.MethodPut, uploadURL.String(), io.NopCloser(file))
	if err != nil {
		closeErr := file.Close()
		return errors.Join(fmt.Errorf("create blob completion request: %w", err), closeErr)
	}
	req.ContentLength = blob.Size
	req.Header.Set("Content-Type", "application/octet-stream")
	response, requestErr := client.http.Do(req)
	closeErr := file.Close()
	if requestErr != nil {
		return errors.Join(fmt.Errorf("upload blob: %w", requestErr), closeErr)
	}
	body, readErr = readAndClose(response, maximumMetadataBytes)
	if response.StatusCode != http.StatusCreated {
		readErr = errors.Join(readErr, fmt.Errorf("registry rejected blob upload (%s): %s", http.StatusText(response.StatusCode), strings.TrimSpace(string(body))))
	}
	return errors.Join(readErr, closeErr)
}

func openRootedFile(path string) (*os.File, error) {
	directory, name := filepath.Split(path)
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, fmt.Errorf("open file parent %s: %w", directory, err)
	}
	file, openErr := root.Open(name)
	rootCloseErr := root.Close()
	if rootCloseErr != nil {
		rootCloseErr = fmt.Errorf("close file parent %s: %w", directory, rootCloseErr)
	}
	if openErr != nil {
		return nil, errors.Join(fmt.Errorf("open rooted file %s: %w", path, openErr), rootCloseErr)
	}
	if rootCloseErr != nil {
		fileCloseErr := file.Close()
		if fileCloseErr != nil {
			fileCloseErr = fmt.Errorf("close rooted file %s: %w", path, fileCloseErr)
		}
		return nil, errors.Join(rootCloseErr, fileCloseErr)
	}
	return file, nil
}

func (client *registryClient) putManifest(ctx context.Context, repository, reference, mediaType string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, client.registryPath("v2", repository, "manifests", reference), strings.NewReader(string(body)))
	if err != nil {
		return fmt.Errorf("create manifest publication request: %w", err)
	}
	req.Header.Set("Content-Type", mediaType)
	req.ContentLength = int64(len(body))
	response, err := client.http.Do(req)
	if err != nil {
		return fmt.Errorf("put manifest: %w", err)
	}
	responseBody, readErr := readAndClose(response, maximumMetadataBytes)
	if response.StatusCode != http.StatusCreated {
		readErr = errors.Join(readErr, fmt.Errorf("registry rejected manifest (%s): %s", http.StatusText(response.StatusCode), strings.TrimSpace(string(responseBody))))
	}
	return readErr
}

func (client *registryClient) resolveLocation(location string) (*url.URL, error) {
	parsed, err := url.Parse(location)
	if err != nil {
		return nil, fmt.Errorf("parse registry upload location: %w", err)
	}
	return client.baseURL.ResolveReference(parsed), nil
}

func (client *registryClient) registryPath(parts ...string) string {
	cleaned := make([]string, 0, len(parts))
	for _, part := range parts {
		cleaned = append(cleaned, strings.Trim(part, "/"))
	}
	result := *client.baseURL
	result.Path = "/" + strings.Join(cleaned, "/")
	return result.String()
}

func readResponse(response *http.Response, expectedStatus, maximumBytes int) ([]byte, error) {
	body, err := readAndClose(response, maximumBytes)
	if response.StatusCode != expectedStatus {
		err = errors.Join(err, fmt.Errorf("registry returned %s: %s", http.StatusText(response.StatusCode), strings.TrimSpace(string(body))))
	}
	return body, err
}

func readAndClose(response *http.Response, maximumBytes int) ([]byte, error) {
	body, readErr := io.ReadAll(io.LimitReader(response.Body, int64(maximumBytes)+1))
	closeErr := response.Body.Close()
	if len(body) > maximumBytes {
		readErr = errors.Join(readErr, fmt.Errorf("registry response exceeds %d bytes", maximumBytes))
	}
	return body, errors.Join(readErr, closeErr)
}

func verifyContent(content []byte, expectedDigest string, expectedSize int64) error {
	if int64(len(content)) != expectedSize {
		return fmt.Errorf("content size is %d bytes, expected %d", len(content), expectedSize)
	}
	hash := sha256.Sum256(content)
	actualDigest := "sha256:" + hex.EncodeToString(hash[:])
	if actualDigest != expectedDigest {
		return fmt.Errorf("content digest is %s, expected %s", actualDigest, expectedDigest)
	}
	return nil
}

func updateImageConfig(base []byte, diffID string, labels map[string]string) ([]byte, error) {
	var config map[string]any
	if err := json.Unmarshal(base, &config); err != nil {
		return nil, fmt.Errorf("decode base config: %w", err)
	}
	rootFS, ok := config["rootfs"].(map[string]any)
	if !ok {
		return nil, errors.New("base config has no rootfs object")
	}
	diffIDs, ok := rootFS["diff_ids"].([]any)
	if !ok {
		return nil, errors.New("base config has no rootfs.diff_ids array")
	}
	rootFS["diff_ids"] = append(diffIDs, diffID)

	history, _ := config["history"].([]any)
	config["history"] = append(history, map[string]any{
		"comment":    "NICo local PXE artifacts",
		"created_by": "nico-local-oci-append",
	})

	runtimeConfig, ok := config["config"].(map[string]any)
	if !ok {
		runtimeConfig = map[string]any{}
		config["config"] = runtimeConfig
	}
	existingLabels, ok := runtimeConfig["Labels"].(map[string]any)
	if !ok {
		existingLabels = map[string]any{}
		runtimeConfig["Labels"] = existingLabels
	}
	for key, value := range labels {
		existingLabels[key] = value
	}
	encoded, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("encode updated config: %w", err)
	}
	return encoded, nil
}

func writeConfigBlob(content []byte, mediaType string) (string, descriptor, error) {
	file, err := os.CreateTemp("", "nico-local-config-*.json")
	if err != nil {
		return "", descriptor{}, fmt.Errorf("create temporary config blob: %w", err)
	}
	path := file.Name()
	writeErr := func() error {
		if err := file.Chmod(0o600); err != nil {
			return fmt.Errorf("set config blob permissions: %w", err)
		}
		if _, err := file.Write(content); err != nil {
			return fmt.Errorf("write config blob: %w", err)
		}
		if err := file.Sync(); err != nil {
			return fmt.Errorf("sync config blob: %w", err)
		}
		return nil
	}()
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		removeErr := os.Remove(path)
		if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			removeErr = fmt.Errorf("remove incomplete config blob: %w", removeErr)
		} else {
			removeErr = nil
		}
		return "", descriptor{}, errors.Join(writeErr, closeErr, removeErr)
	}
	hash := sha256.Sum256(content)
	return path, descriptor{
		MediaType: mediaType,
		Digest:    "sha256:" + hex.EncodeToString(hash[:]),
		Size:      int64(len(content)),
	}, nil
}

func buildLayer(root string) (layerArtifact, error) {
	layerRoot, err := os.OpenRoot(root)
	if err != nil {
		return layerArtifact{}, fmt.Errorf("open layer root %s: %w", root, err)
	}
	file, err := os.CreateTemp("", "nico-local-layer-*.tar.gz")
	if err != nil {
		rootCloseErr := layerRoot.Close()
		if rootCloseErr != nil {
			rootCloseErr = fmt.Errorf("close layer root %s: %w", root, rootCloseErr)
		}
		return layerArtifact{}, errors.Join(fmt.Errorf("create temporary layer: %w", err), rootCloseErr)
	}
	path := file.Name()
	compressedHash := sha256.New()
	gzipWriter := gzip.NewWriter(io.MultiWriter(file, compressedHash))
	gzipWriter.Header.ModTime = time.Unix(0, 0)
	gzipWriter.Header.OS = 255
	diffHash := sha256.New()
	tarWriter := tar.NewWriter(io.MultiWriter(gzipWriter, diffHash))

	walkErr := fs.WalkDir(layerRoot.FS(), ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == "." {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("inspect layer entry %s: %w", path, err)
		}
		linkTarget := ""
		if info.Mode()&os.ModeSymlink != 0 {
			linkTarget, err = layerRoot.Readlink(path)
			if err != nil {
				return fmt.Errorf("read layer symlink %s: %w", path, err)
			}
		} else if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported layer entry type at %s", path)
		}
		header, err := tar.FileInfoHeader(info, linkTarget)
		if err != nil {
			return fmt.Errorf("create layer header for %s: %w", path, err)
		}
		header.Name = filepath.ToSlash(path)
		header.Uid = 0
		header.Gid = 0
		header.Uname = ""
		header.Gname = ""
		header.ModTime = time.Unix(0, 0)
		header.AccessTime = time.Time{}
		header.ChangeTime = time.Time{}
		header.PAXRecords = nil
		if err := tarWriter.WriteHeader(header); err != nil {
			return fmt.Errorf("write layer header for %s: %w", path, err)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		entryFile, err := layerRoot.Open(path)
		if err != nil {
			return fmt.Errorf("open layer file %s: %w", path, err)
		}
		_, copyErr := io.Copy(tarWriter, entryFile)
		closeErr := entryFile.Close()
		return errors.Join(copyErr, closeErr)
	})
	rootCloseErr := layerRoot.Close()
	if rootCloseErr != nil {
		rootCloseErr = fmt.Errorf("close layer root %s: %w", root, rootCloseErr)
	}
	tarCloseErr := tarWriter.Close()
	gzipCloseErr := gzipWriter.Close()
	syncErr := file.Sync()
	closeErr := file.Close()
	combinedErr := errors.Join(walkErr, rootCloseErr, tarCloseErr, gzipCloseErr, syncErr, closeErr)
	if combinedErr != nil {
		removeErr := os.Remove(path)
		if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			combinedErr = errors.Join(combinedErr, fmt.Errorf("remove incomplete layer: %w", removeErr))
		}
		return layerArtifact{}, combinedErr
	}
	info, err := os.Stat(path)
	if err != nil {
		removeErr := os.Remove(path)
		if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, fmt.Errorf("remove unmeasured layer: %w", removeErr))
		}
		return layerArtifact{}, fmt.Errorf("measure layer: %w", err)
	}
	return layerArtifact{
		Path:   path,
		Digest: "sha256:" + hex.EncodeToString(compressedHash.Sum(nil)),
		DiffID: "sha256:" + hex.EncodeToString(diffHash.Sum(nil)),
		Size:   info.Size(),
	}, nil
}
