# Error handling

`vm` is incrementally adopting structured user-facing errors. A structured
error has a short summary, ordered labeled context, an optional hint, a stable
classification, and a wrapped cause. Its default `Error()` rendering omits the
cause and omits `hint:` entirely when no hint exists.

```text
vm: stack file not found
  expected path: /work/vm.yaml
  hint: use '-f <path>' to select a stack file
```

Lower layers return errors without printing or logging them. OS and third-party
failures are classified at a semantic boundary and remain available through
`errors.Is` and `errors.As`; only the command boundary renders the user-facing
message. Normal output does not expose implementation-oriented cause chains or
secret values.

The current structured vertical slice covers stack command validation and stack
file access, type, and decoding errors. Other commands retain their historical
messages while the staged migration in
[`TODO/structured-errors-and-diagnostics.md`](../TODO/structured-errors-and-diagnostics.md)
is completed.
