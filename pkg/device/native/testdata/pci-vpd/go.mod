module github.com/nvidia-dev/vmctl/pkg/device/native/testdata/pci-vpd

go 1.26.10

require github.com/nvidia-dev/vmctl v0.0.0

// Checkout builds and tests use this repository; vm builds use its embedded SDK.
replace github.com/nvidia-dev/vmctl => ../../../../..
