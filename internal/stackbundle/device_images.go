// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
// SPDX-License-Identifier: MIT
package stackbundle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/NVIDIA/vmctl/internal/deviceartifact"
	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	"gopkg.in/yaml.v3"
)

// DeviceImageReplacement is a verified, host-compatible cached package. Only
// its library replaces captured code; device files and execution remain saved.
type DeviceImageReplacement struct {
	Reference, Digest, Library string
	Descriptor                 domain.DeviceDescriptor
}

type restoreDeviceImages struct {
	libraries map[string]string
	manifests map[string][]byte
}

// RestoreWithDeviceImages explicitly selects compatible decoder upgrades. A
// protected input is still authenticated and checked before any state changes.
func (s Service) RestoreWithDeviceImages(ctx context.Context, directory, password string, images map[string]string) error {
	if password != "" {
		return s.restoreProtectedWithImages(ctx, directory, password, images)
	}
	return s.restoreDirectoryWithImages(ctx, directory, true, images)
}

func (s Service) prepareRestoreDeviceImages(ctx context.Context, directory string, b *Bundle, images map[string]string) (plan restoreDeviceImages, resultErr error) {
	plan = restoreDeviceImages{libraries: map[string]string{}, manifests: map[string][]byte{}}
	if len(images) == 0 {
		return plan, nil
	}
	if s.ResolveDeviceImage == nil {
		return plan, failure("checkpoint device image replacement is unavailable", nil)
	}
	keys := make([]string, 0, len(images))
	for name := range images {
		keys = append(keys, name)
	}
	slices.Sort(keys)
	byStack := map[string]map[string]string{}
	resolved := map[string]DeviceImageReplacement{}
	for _, name := range keys {
		key := ""
		for candidate, chunk := range b.Devices {
			if chunk.Spec.Name == name {
				key = candidate
				break
			}
		}
		if key == "" {
			return plan, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "checkpoint device was not found", Fields: []diagnostic.Field{{Label: "device", Value: name}}, Hint: "use the captured stack/device name"}
		}
		chunk := b.Devices[key]
		if chunk.Spec.Image == "" || chunk.Spec.Build != "" {
			return plan, failure("checkpoint device replacement requires an image-backed device", fmt.Errorf("device %s", name))
		}
		replacement, ok := resolved[images[name]]
		if !ok {
			var err error
			replacement, err = s.ResolveDeviceImage(ctx, images[name])
			if err != nil {
				return plan, err
			}
			resolved[images[name]] = replacement
		}
		if !deviceartifact.ValidDigest(replacement.Digest) || !strings.HasSuffix(replacement.Reference, "@"+replacement.Digest) || replacement.Library == "" {
			return plan, failure("checkpoint replacement device package is invalid", fmt.Errorf("device %s", name))
		}
		if !reflect.DeepEqual(chunk.Spec.Descriptor, replacement.Descriptor) {
			return plan, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "checkpoint replacement device descriptor differs", Fields: []diagnostic.Field{{Label: "device", Value: name}}, Hint: "select a package with the exact captured hardware descriptor"}
		}
		info, err := os.Stat(replacement.Library)
		if err != nil {
			return plan, err
		}
		if !info.Mode().IsRegular() {
			return plan, failure("checkpoint replacement library is not a regular file", fmt.Errorf("device %s", name))
		}
		if _, ok := chunk.Files["library.so"]; !ok {
			return plan, failure("checkpoint device library is missing", fmt.Errorf("device %s", name))
		}
		chunk.Spec.Image, chunk.Spec.ImageDigest = replacement.Reference, replacement.Digest
		b.Devices[key] = chunk
		plan.libraries[key] = replacement.Library
		if byStack[chunk.Spec.Stack] == nil {
			byStack[chunk.Spec.Stack] = map[string]string{}
		}
		byStack[chunk.Spec.Stack][deviceChunkName(chunk.Spec.Stack, name)] = replacement.Reference
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return plan, err
	}
	defer func() { resultErr = errors.Join(resultErr, root.Close()) }()
	for _, member := range b.members() {
		changes := byStack[member.Registration.Name]
		if len(changes) == 0 {
			continue
		}
		if member.YAML == nil {
			return plan, failure("checkpoint device replacement requires a saved stack manifest", nil)
		}
		data, err := root.ReadFile(member.YAML.Path)
		if err != nil {
			return plan, err
		}
		updated, err := replaceManifestDeviceImages(data, changes)
		if err != nil {
			return plan, err
		}
		plan.manifests[member.Registration.Name] = updated
	}
	return plan, nil
}

func mappingEntry(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

func replaceManifestDeviceImages(data []byte, images map[string]string) ([]byte, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return nil, err
	}
	if len(document.Content) != 1 {
		return nil, failure("checkpoint stack manifest is invalid", nil)
	}
	devices := mappingEntry(document.Content[0], "devices")
	keys := make([]string, 0, len(images))
	for name := range images {
		keys = append(keys, name)
	}
	slices.Sort(keys)
	for _, name := range keys {
		image := mappingEntry(mappingEntry(devices, name), "image")
		if image == nil || image.Kind != yaml.ScalarNode || image.Anchor != "" {
			return nil, failure("checkpoint device declaration has no scalar image reference", fmt.Errorf("device %s", name))
		}
		image.Tag, image.Value = "!!str", images[name]
	}
	return yaml.Marshal(&document)
}

func writeRestoredManifest(path string, data []byte) (resultErr error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	if _, err := file.Write(data); err != nil {
		return err
	}
	return file.Sync()
}
