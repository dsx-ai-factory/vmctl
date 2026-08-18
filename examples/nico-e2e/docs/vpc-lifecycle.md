# VPC lifecycle

The recorded VPC acceptance is a separate tower-operated stage after PXE/scout
has driven both managed hosts to `Ready` and DPU-agent association checks have
passed. These host-side scripts observe its published result:

```sh
./examples/nico-e2e/verify-vpc-state.sh
./examples/nico-e2e/verify-vpc-lifecycle.sh
```

They do not advance PXE/scout or execute the VPC lifecycle. Do not treat a
healthy base deployment alone as proof that the stage ran. Tower must remain
the actor for NICo operations; the host must not program the dataplane
directly.
