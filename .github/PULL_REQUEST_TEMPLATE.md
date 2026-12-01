## Summary

<!-- Briefly describe what this PR changes and why. -->

## Related Issue

<!-- Closes #123 (if applicable) -->

## Verification Checklist

- [ ] `make fmt-check` passes (`gofmt -l cmd internal` is clean)
- [ ] `make vet` passes (`go vet ./...`)
- [ ] `make test` passes (`go test -race -count=1 ./...`) with no writes to real `$HOME`
- [ ] Every modified `.go` file remains under 1,000 LOC
- [ ] No new `go.mod` dependencies added (or explicitly discussed and approved)
- [ ] Security invariants preserved (no shell injection, pinned system paths, `0700`/`0600` perms, secret redaction)
