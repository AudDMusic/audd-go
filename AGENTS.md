# AGENTS.md

This repository is the official Go SDK for the AudD music recognition API, the module `github.com/AudDMusic/audd-go` (package `audd`). It wraps the API (`https://api.audd.io/`, `https://enterprise.audd.io/`): recognition, enterprise recognition of long files, streams and longpoll, custom catalog uploads.

## Layout

One package at the repository root:

- `client.go`: `Client`, `NewClient`, `Recognize` / `RecognizeEnterprise` and their options
- `models.go`: response types and the lenient decoder (`lenientUnmarshal`)
- `errors.go`: the error types (`AudDAPIError`, `AudDConnectionError`, ...); `retry.go`, `http.go`, `source.go`: retries, transport, source detection
- `streams.go`, `plays.go`, `longpoll.go`, `custom_catalog.go`, `advanced.go`: the `Streams()`, `CustomCatalog()` and `Advanced()` namespaces
- `compat.go`: the v0 API (`RecognizeByUrl`, `Song`, the `Audd*` aliases), kept until v2.0.0
- `version.go`: `Version`, sent in the User-Agent
- `*_test.go`: offline tests against `httptest` servers; `testdata/`: their fixtures
- `contract_test.go`: response parsing checked against fixtures from AudDMusic/audd-openapi
- `integration_test.go`: live API tests behind the `integration` build tag
- `examples/`: runnable programs

## Commands

What CI runs (`.github/workflows/ci.yml`, Go 1.21, 1.22, 1.23, oldstable and stable; `go.mod` targets Go 1.21):

```sh
go vet ./...
go test -count=1 ./...
golangci-lint run
```

CI runs golangci-lint (latest) through `golangci/golangci-lint-action`; the last line is the same check run locally.

Contract tests (`.github/workflows/contract.yml`) need a checkout of https://github.com/AudDMusic/audd-openapi; without one they skip:

```sh
AUDD_OPENAPI_FIXTURES=../audd-openapi/fixtures go test -count=1 -run Contract -v ./...
```

## Tests and the live API

- Tests must not call the live API. Point the client at an `httptest` server, as `newMockClient` in `client_test.go` does.
- `go test -tags=integration ./...` sends real requests to `https://api.audd.io/`, with the public `test` token when `AUDD_API_TOKEN` is unset. Don't run it unless asked.
- Never put a real API token in code, tests, fixtures or docs. Use `your-api-token`.

## Conventions a change must keep

- Every public method has a plain form and a context form: `Foo(args)` uses `context.Background()`, `FooContext(ctx, args)` takes the context first. Add both for any new method; `nonctx_test.go` covers the plain forms.
- Decoding never fails on a missing or wrong-typed field: a convertible value is coerced, anything else is left at its zero value or `nil` and the rest of the result survives. Errors come only from `status: error` responses, undecodable JSON, transport failures and invalid caller input.
- `Recognize` returns a `nil` result and a `nil` error when the request succeeded and no song matched.
- Type names use `AudD` casing (`AudDAPIError`, `AudDEvent`), never `Audd`. The `Audd*` aliases in `compat.go` exist for older code only; don't add new ones.
- Keep the v0 API in `compat.go` working; it stays until v2.0.0.
- Results keep an `Extras` map for server fields outside the typed surface; options structs take `ExtraParameters`, and a typed field wins on collision.
- Recognition is retried only when no connection could be made and after a 5xx, and `CustomCatalog().Add` is never retried automatically.
- README.md is the full reference. Update it when the public API changes; CHANGELOG.md records releases.
- Pushing a `v*` tag runs `.github/workflows/release.yml`, which checks the tag against `Version` in `version.go`, runs the tests and notifies pkg.go.dev. Don't tag unless asked.

## Using this SDK in another project

```sh
go get github.com/AudDMusic/audd-go
```

From the README:

```go
package main

import (
    "fmt"
    "log"

    audd "github.com/AudDMusic/audd-go"
)

func main() {
    client := audd.NewClient("your-api-token")
    defer client.Close()

    result, err := client.Recognize("https://audd.tech/example.mp3", nil)
    if err != nil {
        log.Fatal(err)
    }
    if result == nil {
        fmt.Println("no match")
        return
    }
    fmt.Printf("%s — %s\n", result.Artist, result.Title)
}
```

- `audd.NewClient("")` reads the token from `AUDD_API_TOKEN`. Get a token at https://dashboard.audd.io.
- For long files (full songs, videos, broadcasts, DJ sets) use the enterprise endpoint. It counts one request per 12 seconds of audio, so always set `Limit` while developing (from the README):

  ```go
  limit := 1 // recognize at most one chunk while you try it out
  matches, err := client.RecognizeEnterprise("/path/to/long-recording.mp3", &audd.EnterpriseOptions{Limit: &limit})
  ```

- Full docs: https://docs.audd.io/sdks/go (markdown: https://docs.audd.io/sdks/go.md). Guide for agents adding AudD to a project: https://docs.audd.io/AGENTS.md
