# lyn

Opinionated static site generator for gtm sites. Keep `README.md` in sync with behavior.

- Track the current Go toolchain (`go 1.28rc1` until `1.28.0` ships): bump `go.mod`, run `go get -u ./... && go mod tidy`, and release `lyn`. No compatibility code for older Go. Dependencies: `sky`, `goldmark`, `tdewolff` minify/parse, `x/image`, `x/text` (add others only with a measured reason).
- One way per task: no extra options, flags, config keys, formats, or fallbacks; document any new mechanism in `README.md`.
- Fail the build on anything broken or unused; pair every new feature with rot-prevention checks and a case in `build/build_test.go` (`TestFailures`).
- Incremental correctness: record every new template-readable input in `build/render.go`, invalidate it in `Builder.dirty`, and add a mutation to the randomized equivalence tests.
- Pipeline changes: compare repeated manual runs of the `README.md` benchmarks before/after; investigate time, allocation, or work regressions. Keep CI regression tests on deterministic work counts, never wall-clock timing.
- No comments in Go code. Require `gofmt`, `go vet ./...`, and `go test ./...` before committing.
