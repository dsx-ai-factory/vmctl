# Checkpoint device decoder replacement

Run `test.sh` with `vm` selecting the Core build under test and a new
`VM_CHECKPOINT_TEST_OUTPUT` directory. Requires managed native devices, KVM,
and `library/ubuntu-26.04-amd64:latest`.

The fixture writes guest RAM and native registers, then takes a protected
snapshot. Its original decoder deliberately rejects restore. A second package
has an identical hardware descriptor and a corrected decoder. Restoring the
same snapshot with `--device-image checkpoint-image/nic=localhost/checkpoint-image:fixed`
must preserve the guest boot ID, RAM marker, and register value. The test also
checks that the ciphertext remains unchanged and that the restored manifest
pins the replacement package and can be applied without restarting the guest.

The option requires an already cached, host-compatible package with the exact
captured hardware descriptor. The package author must also preserve the saved
checkpoint format; descriptor equality alone cannot establish decoder compatibility.
