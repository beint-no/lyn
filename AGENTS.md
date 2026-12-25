# lyn

Opinionated static site generator for the gtm sites. README.md is
the user reference; keep it in sync with behaviour.

* Go, current toolchain only (`go.mod` currently tracks `go 1.28rc1` until
  `1.28.0` ships): when Go ships a release, set the `go` directive in `go.mod`
  to it, run `go get -u ./...` and `go mod tidy`, and release lyn. No
  compatibility code for older Go. Dependencies: `sky`, `goldmark`, `tdewolff`
  minify/parse, `x/image`, `x/text`. Add others only with a measured reason.
* One way to do each thing. Do not add options, flags, config keys, alternative
  formats or fallbacks. A missing capability is added as the single obvious
  mechanism and documented in README.md.
* Anything broken or unused fails the build. New features come with the checks
  that keep them from rotting, plus a case in `build/build_test.go` TestFailures.
* Incremental correctness: any new input a template can read must be recorded
  by the recorder (`build/render.go`) and invalidated in `Builder.dirty`. Add a
  mutation to the randomized equivalence tests for it.
* For build pipeline changes, compare repeated runs of the same lyn benchmarks
  before and after the change as described in README.md. Investigate regressions
  in time, allocations or work performed. Keep benchmarks manual. Use
  deterministic work counts for CI regression tests. Never gate CI on timing.
* No comments in code. `gofmt`, `go vet ./...` and `go test ./...` must pass
  before committing.
