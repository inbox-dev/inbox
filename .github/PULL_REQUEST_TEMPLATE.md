## Summary

<!-- Briefly describe what changed and why. -->

## Related Issue

<!-- Link an issue when applicable, e.g. Closes #12 -->

## Checklist

- [ ] Core Go packages (`cmd/`, `internal/`) remain zero external dependencies (`go.mod` unchanged) and emit no editor-specific URI schemes
- [ ] `go test ./...` and `go vet ./...` pass
- [ ] `pnpm --dir clients check` passes (if `clients/` changed)
- [ ] Updated relevant docs / `README.md` / `README.zh.md` (if user-facing behavior changed)
