// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/devicecore/transport"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"golang.org/x/sys/unix"
)

type NativeDevice struct {
	Library       string
	VendorID      uint16
	DeviceID      uint16
	BARSize       uint64
	Configuration transport.Configuration
}

func nativeConfigName(index int) string { return "device-" + strconv.Itoa(index) + ".json" }

func removeDeviceConfigurations(directory *os.File, path string, count int) error {
	var result error
	for i := 0; i < count; i++ {
		result = errors.Join(result, removeRuntimeArtifact(directory, path, nativeConfigName(i), "device launch configuration"))
	}
	return result
}

func nativeDeviceArguments(request StartRequest, runtime Runtime, isa, machine string) ([]string, error) {
	if len(request.Devices) == 0 {
		return nil, nil
	}
	board := strings.Split(machine, ",")[0]
	if len(request.Devices) > 1 || !((isa == "x86_64" && board == "q35") || (isa == "aarch64" && board == "virt")) {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native PCI devices require at most one attachment per x86_64 q35 or aarch64 virt guest"}
	}
	var args []string
	for i, d := range request.Devices {
		if !filepath.IsAbs(d.Library) || d.BARSize < 4096 || d.BARSize > 1<<30 || d.BARSize&(d.BARSize-1) != 0 || d.VendorID == 0 || d.DeviceID == 0 {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native PCI device configuration is invalid"}
		}
		// QEMU's key/value parser escapes a literal comma by doubling it.
		escape := func(s string) string { return strings.ReplaceAll(s, ",", ",,") }
		config := filepath.Join(filepath.Dir(runtime.PIDFile), nativeConfigName(i))
		args = append(args, "-device", "pcie-root-port,id=vm-native-port,chassis=33,slot=18,bus=pcie.0,addr=0x12",
			"-device", fmt.Sprintf("vmctl-pci,id=vm-native-device,bus=vm-native-port,addr=0,library=%s,config=%s,vendor-id=%d,device-id=%d,bar-size=%d", escape(d.Library), escape(config), d.VendorID, d.DeviceID, d.BARSize))
	}
	return args, nil
}

func writeDeviceConfigurations(directory *os.File, directoryPath string, devices []NativeDevice) error {
	for i, d := range devices {
		if err := d.Configuration.Validate(); err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device peer authorization is invalid", Cause: err}
		}
		data, err := json.Marshal(d.Configuration) // #nosec G117 -- private launch material goes only to an owner-only runtime file, removed after device realization.
		if err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "device launch configuration cannot be encoded", Cause: err}
		}
		if err := writeDeviceConfiguration(directory, directoryPath, nativeConfigName(i), data); err != nil {
			return err
		}
	}
	return nil
}

func writeDeviceConfiguration(directory *os.File, path, name string, data []byte) (returnErr error) {
	if err := removeRuntimeArtifact(directory, path, name, "device launch configuration"); err != nil {
		return err
	}
	fd, err := unix.Openat(int(directory.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return runtimeValidationError(path, "device launch configuration cannot be created", err)
	}
	file := os.NewFile(uintptr(fd), filepath.Join(path, name))
	defer func() {
		if err := file.Close(); err != nil {
			returnErr = errors.Join(returnErr, runtimeValidationError(path, "device launch configuration cannot be closed", err))
		}
	}()
	if _, err := file.Write(data); err != nil {
		return runtimeValidationError(path, "device launch configuration cannot be written", err)
	}
	if err := file.Sync(); err != nil {
		return runtimeValidationError(path, "device launch configuration cannot be saved", err)
	}
	return nil
}
