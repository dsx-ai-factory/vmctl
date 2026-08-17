# Ubuntu worker profile

This example profile suite provides `ubuntu/worker`, a minimal Ubuntu 26.04
worker image with a `vm` user, two CPUs, 2 GiB of memory, one worker NIC, and
SSH access over the host-to-guest vsock transport.

Build the repository commands and the profile image with repository-local
state:

```sh
just build
PATH="$PWD/build/bin:$PATH" build/bin/vm --state-dir .state profile build ubuntu/worker
```

Run a worker on an existing network:

```sh
PATH="$PWD/build/bin:$PATH" build/bin/vm --state-dir .state run \
  --name ubuntu-worker --profile ubuntu/worker --network default
```
