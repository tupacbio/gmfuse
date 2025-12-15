# AGENTS.md

## Build & Test Commands
- **Build:** `make build` (runs generate, imports, fmt, vet, build)
- **Test all:** `make test` or `CGO_ENABLED=0 go test -timeout 5m -count 1 ./...`
- **Single test:** `go test -v -run TestName ./path/to/package/...`
- **Lint:** `golangci-lint run -E=goimports,unused --timeout 3m0s`
- **Format:** `make fmt` (runs goimports, go mod tidy, go fmt)

## Code Style
- **Imports:** Group in order: 1) stdlib, 2) external deps, 3) internal (`github.com/googlecloudplatform/gcsfuse/v3/...`), separated by blank lines
- **Formatting:** Use `goimports` for import sorting; run `make fmt` before commits
- **Naming:** PascalCase for exported types/funcs, camelCase for unexported; packages are lowercase single words
- **Errors:** Wrap with `fmt.Errorf("context: %w", err)`; return `(result, error)` tuples
- **Tests:** Use `stretchr/testify` for assertions; follow AAA pattern (Arrange-Act-Assert)
- **Headers:** All files need Apache 2.0 license header (Copyright Google LLC)
- **Concurrency:** Use `GUARDED_BY`, `LOCKS_REQUIRED` annotations in comments
- **New features:** Gate behind `--experimental-` prefixed flags, mark as hidden
