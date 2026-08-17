# VPC lifecycle

VPC scripts are available but are not part of the current successful tier:

```sh
./examples/nico-e2e/verify-vpc-state.sh
./examples/nico-e2e/verify-vpc-lifecycle.sh
```

Run them only after PXE/scout has driven both managed hosts to `Ready` and the
DPU-agent association checks have passed. The tower must remain the actor for
these operations; the host must not program the dataplane directly.
