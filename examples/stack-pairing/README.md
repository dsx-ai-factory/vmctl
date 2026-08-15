# Stack pairing

This minimal stack declares one cross-node segment without requiring an image
or a running VM. Use the same file on two hosts when exercising the offline
`vm network pair offer`, `accept`, and `complete` exchange.

The pair owns and retains the shared `vm` network namespace. VMs attached to
`fabric` can be added later without changing the pair identity.
