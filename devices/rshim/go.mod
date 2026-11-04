module github.com/nvidia-dev/vmctl/devices/rshim

go 1.26.10

require (
	github.com/diskfs/go-diskfs v1.9.2
	github.com/nvidia-dev/vmctl v0.0.0
	github.com/ulikunitz/xz v0.5.15
)

require (
	github.com/elliotwutingfeng/asciiset v0.0.0-20260129054604-cfde2086bc57 // indirect
	github.com/google/uuid v1.6.0 // indirect
)

// Checkout tests use this repository; vm device builds use the embedded SDK.
replace github.com/nvidia-dev/vmctl => ../..
