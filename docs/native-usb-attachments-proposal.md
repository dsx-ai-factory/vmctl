# Support USB-only attachments for native device ports

## Motivation

A native package can currently expose a PCI function or declare a chip port for VM control. A USB peripheral on a BMC board needs a model that can start without a PCI function. The BMC must discover it through its emulated USB host controller even when the managed machine is powered off.

## Proposed behavior

A package declares its supported port interfaces. When a device instance is configured, the package selects an interface from its declaration. Planning and runtime must agree on the selection. Existing package descriptors retain their current meaning. The planner checks the selected interface against the VM board and reports the VM, board, port and missing capability on failure.

The USB attachment owns model startup and shutdown with the guest-facing VM. Evaluate QEMU USB redirection for the transport before introducing another backend. Device-specific parameter names and USB protocol implementation belong in the package.

## Acceptance criteria

- A generic native USB peripheral enumerates on a supported guest USB controller without allocating a PCI function for the peripheral.
- Unsupported attachments fail during planning with an actionable diagnostic.
- Existing native PCI packages keep their descriptor and launch behavior.
- Stopping and restarting the VM releases the previous endpoint and permits fresh enumeration.

Firmware enumeration with the managed DPU powered off belongs to the follow-up RShim package test.
