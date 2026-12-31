# audd-go

[![Powered by AudD](https://img.shields.io/badge/Music_Recognition-AudD_API-2a4eef)](https://audd.io)
[![CI](https://github.com/AudDMusic/audd-go/actions/workflows/ci.yml/badge.svg)](https://github.com/AudDMusic/audd-go/actions/workflows/ci.yml)
[![Contract](https://github.com/AudDMusic/audd-go/actions/workflows/contract.yml/badge.svg)](https://github.com/AudDMusic/audd-go/actions/workflows/contract.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/AudDMusic/audd-go.svg)](https://pkg.go.dev/github.com/AudDMusic/audd-go)
[![Go Report Card](https://goreportcard.com/badge/github.com/AudDMusic/audd-go)](https://goreportcard.com/report/github.com/AudDMusic/audd-go)

Official Go SDK for [music recognition API](https://audd.io): identify music from a short audio clip, a long audio file, or a live stream.

The API itself is so simple that it can easily be used even without an SDK: [docs.audd.io](https://docs.audd.io).

## Hello, AudD

```sh
go get github.com/AudDMusic/audd-go
```

Get your API token at [dashboard.audd.io](https://dashboard.audd.io). The first 300 requests are free.

Identify a song hosted at a URL:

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

Identify a song from a local file path:

```go
result, err := client.Recognize("/path/to/clip.mp3", nil)
```

`Recognize` accepts a URL string, a file-path string, `[]byte`, or any
`io.Reader`. For longer audio files, use `RecognizeEnterprise`, which
returns `[]EnterpriseMatch` across the file's 12-second chunks:

```go
limit := 1 // recognize at most one chunk while you try it out
matches, err := client.RecognizeEnterprise("/path/to/long-recording.mp3", &audd.EnterpriseOptions{Limit: &limit})
```

Each match carries the same core tags plus `Score`, `StartSeconds`, `EndSeconds`,
`StartOffset`, `EndOffset`, `ISRC`, `UPC`; matches from your custom catalog
carry `AudioID` instead of the public tags (`IsCustomMatch()` /
`IsPublicMatch()` tell them apart). Access to `ISRC`, `UPC`, and
`Score` requires a Startup plan or higher — [contact us](mailto:api@audd.io)
for enterprise features.

`StartSeconds` and `EndSeconds` (`*float64`) tell you where the song plays
in your file, in seconds — the match's position measured from the start of
the upload. They are precise because the SDK requests accurate offsets by
default; set `AccurateOffsets` to a non-nil `false` to opt out. `StartOffset`
and `EndOffset` sit behind them as the raw fragment-relative milliseconds.
`StartSeconds`/`EndSeconds` are `nil` when a chunk arrives without a usable
offset, and `EndSeconds` also if the response doesn't say where the song ends.

Every method has an explicit-context twin: `RecognizeContext(ctx, source, opts)`,
`Streams().AddContext(ctx, req)`, `Advanced().FindLyricsContext(ctx, query)`,
and so on. The plain form is the default for short scripts; the
`*Context` form is what you reach for in servers and pipelines that need
cancellation, deadlines, or a context-propagated tracing span.

Requires Go 1.21+.

## Authentication

Pass your token to `NewClient`:

```go
client := audd.NewClient("your-api-token")
```

Or leave it empty and the SDK reads the `AUDD_API_TOKEN` environment variable:

```go
// AUDD_API_TOKEN=your-token ...
client := audd.NewClient("")
```

Get a real token at [dashboard.audd.io](https://dashboard.audd.io). The
public `"test"` token works for `Recognize`, up to 10 requests a day.

For long-running services that pull tokens from a secret manager and need to
swap them without restarting:

```go
if err := client.SetAPIToken(newToken); err != nil {
    log.Fatal(err)
}
```

In-flight requests continue with the previous token; subsequent ones use the
new value.

If you'd rather fail fast at construction time when no token is configured,
use `NewClientStrict`, which returns `audd.ErrMissingAPIToken`.

## What you get back

By default `Recognize` returns the core tags plus AudD's universal song link —
no metadata-block opt-in needed:

```go
result, err := client.Recognize("https://audd.tech/example.mp3", nil)
if err != nil { log.Fatal(err) }
if result == nil { return } // no match

fmt.Println(result.Artist, "—", result.Title)
fmt.Println("Album:        ", result.Album)
fmt.Println("Released:     ", result.ReleaseDate)
fmt.Println("Label:        ", result.Label)
fmt.Println("AudD song:    ", result.SongLink) // links into every provider

// Helpers, driven off SongLink — work without any ReturnMetadata opt-in:
fmt.Println("Cover art:    ", result.ThumbnailURL())
fmt.Println("On Spotify:   ", result.StreamingURL(audd.ProviderSpotify))
for provider, url := range result.StreamingURLs() {
    fmt.Printf("  %s -> %s\n", provider, url)
}
```

If you need provider-specific metadata blocks, opt in per call. Request only
what you need — each provider you ask for adds latency:

```go
result, err := client.Recognize("https://audd.tech/example.mp3", &audd.RecognizeOptions{
    ReturnMetadata: "apple_music,spotify",
})
if err != nil { log.Fatal(err) }
if result == nil { return } // no match

if result.AppleMusic != nil {
    fmt.Println("Apple Music:", result.AppleMusic.URL)
}
if result.Spotify != nil {
    fmt.Println("Spotify URI:", result.Spotify.URI)
}
fmt.Println("Preview:    ", result.PreviewURL()) // first preview across requested providers, "" if none
```

Valid `ReturnMetadata` values: `apple_music`, `spotify`, `deezer`,
`musicbrainz`. The metadata-block fields (`AppleMusic`, `Spotify`,
`Deezer`) are pointers and may be nil; `MusicBrainz` is a slice — guard
accordingly.

### Reading additional metadata

`result.Extras` is a `map[string]json.RawMessage` of every server field outside
the typed surface; `result.RawResponse` is the original JSON object:

```go
if raw, ok := result.Extras["song_length"]; ok {
    var seconds int
    _ = json.Unmarshal(raw, &seconds)
    fmt.Println("song length:", seconds)
}

// Same channel exists on every metadata block:
if result.AppleMusic != nil {
    if raw, ok := result.AppleMusic.Extras["genreNames"]; ok {
        var genres []string
        _ = json.Unmarshal(raw, &genres)
    }
}
```

For the *request* side, every options struct has an `ExtraParameters
map[string]string` field that's sent as additional form fields — useful
for parameters the SDK doesn't expose as typed options:

```go
result, err := client.Recognize(url, &audd.RecognizeOptions{
    ReturnMetadata: "apple_music",
    ExtraParameters: map[string]string{
        "some_beta_flag": "true",
    },
})
```

Typed fields win on collision: if the same key appears in both
`ExtraParameters` and a typed field, the typed value is sent.

## Errors

Match by category with sentinel errors:

```go
import "errors"

result, err := client.Recognize(source, nil)
switch {
case errors.Is(err, audd.ErrAuthentication):
    // 900 / 901 / 903 — token problems
case errors.Is(err, audd.ErrQuota):
    // 902 — quota exceeded
case errors.Is(err, audd.ErrInvalidAudio):
    // 300 / 400 / 500 — audio is the problem
case errors.Is(err, audd.ErrRateLimit):
    // 611 / 613 / 614 — back off and retry
case errors.Is(err, audd.ErrServer):
    // 5xx, non-JSON gateway responses
case err != nil:
    log.Println("audd:", err)
}
```

For the underlying numeric code, message, and request ID, extract the typed
error:

```go
var apiErr *audd.AudDAPIError
if errors.As(err, &apiErr) {
    log.Printf("[#%d] %s (request_id=%s)", apiErr.ErrorCode, apiErr.Message, apiErr.RequestID)
}
```

Sentinels: `ErrAuthentication`, `ErrQuota`, `ErrSubscription`,
`ErrCustomCatalogAccess`, `ErrInvalidRequest`, `ErrInvalidAudio`,
`ErrRateLimit`, `ErrStreamLimit`, `ErrNotReleased`, `ErrBlocked`,
`ErrNeedsUpdate`, `ErrServer`, `ErrConnection`, `ErrSerialization`.

## Configuration

```go
client := audd.NewClient("your-api-token",
    audd.WithMaxAttempts(5),
    audd.WithBackoffFactor(time.Second),
    audd.WithStandardTimeout(2*time.Minute),
    audd.WithEnterpriseTimeout(2*time.Hour),
    audd.WithHTTPClient(&http.Client{ /* corporate proxy, mTLS, etc. */ }),
    audd.WithOnEvent(func(e audd.AudDEvent) { /* see Observability */ }),
    audd.WithOnDeprecation(func(msg string) {
        // Server-side soft-deprecation warnings (code 51) land here.
        slog.Warn("audd-deprecation", "msg", msg)
    }),
)
```

An injected `http.Client` carries every request, enterprise uploads and
longpoll waits included. Leave its `Timeout` at 0: the SDK bounds each
request itself (the standard and enterprise timeouts above, the poll
timeout plus 10 seconds for longpoll, 90 seconds for past plays and the
[custom catalog](#custom-catalog-advanced), 150 seconds for airplay reports, and
5 minutes for an upload to the custom catalog), and a non-zero `Timeout`
caps them all.

Retries are cost-aware:

- Read endpoints retry on 408/429/5xx and any net error.
- Recognition endpoints retry only on 5xx and pre-upload connection failures
  (DNS, TCP dial). A 5xx arrives after the upload, so each retry sends the
  audio again: with `WithMaxAttempts(1)`, every call is sent once. After a
  timeout, or when the connection breaks after the upload, a call isn't sent
  again, because the server may already have the audio.
- Mutating endpoints retry only on pre-upload connection failures.
- `CustomCatalog().Add` is sent once and never retried automatically: check
  the error before sending it again (an upload to an `audio_id` that already
  holds a song replaces it).

## Observability

`WithOnEvent` receives a structured `AudDEvent` for every `request` /
`response` / `exception` on the wire — method/URL/status/elapsed/request_id,
no api_token, no body bytes. It pairs cleanly with the standard library's
[`log/slog`](https://pkg.go.dev/log/slog), so every API call shows up as a
structured JSON log record. See
[`examples/observability_slog`](./examples/observability_slog) for a ~50-line
drop-in.

## Streams

Stream recognition turns AudD into a continuous monitor for an audio stream
(internet radio, Twitch, YouTube live, raw HLS/Icecast) and notifies you for
every recognized song. Set up streams once, then receive matches via a
callback URL, poll for them, or
[read the plays later](#past-plays-and-airplay-reports).

```go
streams := client.Streams()

// 1. Tell AudD where to POST recognition results for your account.
err := streams.SetCallbackUrl("https://your.app/audd/callback", &audd.SetCallbackUrlOptions{
    ReturnMetadata: "apple_music,spotify",
})
if err != nil { log.Fatal(err) }

// 2. Add streams to monitor.
for _, s := range []audd.AddStreamRequest{
    {URL: "https://example.com/radio.m3u8", RadioID: 1},
    {URL: "twitch:somechannel", RadioID: 2},
} {
    if err := streams.Add(s); err != nil { log.Fatal(err) }
}

// 3. Inspect what you have configured.
list, err := streams.List()
if err != nil { log.Fatal(err) }
for _, s := range list {
    fmt.Println(s.RadioID, s.URL, "running:", s.StreamRunning)
}
```

Inside your callback receiver, parse the POST body into a typed payload:

```go
http.HandleFunc("/audd/callback", func(w http.ResponseWriter, r *http.Request) {
    match, notif, err := audd.HandleCallback(r)
    switch {
    case err != nil:
        log.Println("not a callback:", err)
    case match != nil:
        log.Println(match.Song.Artist, "—", match.Song.Title)
    case notif != nil:
        log.Println("notification:", notif.NotificationMessage)
    }
    w.WriteHeader(http.StatusOK) // in every case
})
```

Answer `200 OK` to every POST on the callback path, and log a body you can't
read: a callback that gets another status is [put in a queue and sent
again](https://docs.audd.io/streams#using-callbacks).

A match is one play of a song. `match.Song` is the top match;
`match.Alternatives` can have other candidates for the same play, sometimes
with a different artist or title.

`HandleCallback(r)` reads the body and parses it. Use `audd.ParseCallback(body)` instead if you already have the bytes (queue consumer, replay tool).

See [`examples/streams_callback_handler`](./examples/streams_callback_handler)
and [`examples/streams_setup`](./examples/streams_setup) for runnable code.

### Receiving events without a callback URL (longpoll)

If hosting a callback receiver isn't an option, longpoll for events from the
client side. Three typed channels — Matches, Notifications, Errors — drive a
`select` loop. Errors closes when the poll ends, after sending the reason if
there is one:

```go
ctx, cancel := context.WithCancel(context.Background())
defer cancel()

radioID := 1 // any integer you choose — your handle for this stream
poll, err := streams.LongpollByRadioIDContext(ctx, radioID, nil)
if err != nil { log.Fatal(err) }
defer poll.Close()

for {
    select {
    case m, ok := <-poll.Matches:
        if ok {
            fmt.Println("matched:", m.Song.Artist, "—", m.Song.Title)
        }
    case n, ok := <-poll.Notifications:
        if ok {
            fmt.Println("notification:", n.NotificationMessage)
        }
    case err, ok := <-poll.Errors:
        if ok {
            log.Fatal(err) // the poll has stopped
        }
        return // ctx was cancelled or the poll was closed
    }
}
```

Events arrive in order, and each request asks only for events newer than
the last one. Network failures and 5xx responses are retried with backoff
(`WithMaxAttempts` sets the budget); the poll stops with an error once the
budget is spent, or straight away if the server rejects the request itself,
such as a `Timeout` outside 1–120 seconds (`audd.ErrInvalidRequest`).
Longpoll requests carry only the category, never your API token.

For browser widgets, embedded UIs, or anywhere you need to consume a category
without leaking the API token, use the tokenless variant — same channels,
same select loop:

```go
consumer := audd.NewLongpollConsumer(category)
defer consumer.Close()
poll := consumer.Iterate(nil)
defer poll.Close()
// then the same select loop as above
```

`audd.DeriveLongpollCategory(token, radioID)` is also available as a package
function for computing categories on a server and shipping them to a frontend
that runs `NewLongpollConsumer`.

### Past plays and airplay reports

AudD stores the plays of your streams for 13 months, so you can also read
them later, without a server of your own. `Plays` goes through all the plays
in a time range:

```go
start := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
end := start.AddDate(0, 0, 7)

plays := streams.Plays(&audd.StreamPlaysOptions{
    RadioIDs: []int{42},
    From:     start,
    To:       end,
})
for plays.Next() {
    play := plays.Play()
    fmt.Println(play.Timestamp, play.Song.Artist, "—", play.Song.Title)
}
if err := plays.Err(); err != nil { log.Fatal(err) }
```

A play has everything that a match from a callback has, and also a `PlayID`
and a `StartTime`. Leave out the `RadioIDs` to get the plays of all your
streams. Without times, you get the last 24 hours. `PlaysPage` returns a
single page with a `NextCursor`, for example for a web page with a "Next"
button.

`Report` counts the plays of each song:

```go
rows, err := streams.Report(&audd.StreamReportOptions{
    From:    start,
    To:      end,
    GroupBy: "song",
})
if err != nil { log.Fatal(err) }
for _, row := range rows {
    fmt.Println(row.Plays, row.Artist, "—", row.Title)
}
```

Without `GroupBy`, there's a row for each stream, song and day. The days are
in UTC, or in the time zone that you set as `TimeZone`, for example
`Europe/Berlin`. If you set one, let the report begin and end at midnight
there, too: otherwise, the first and the last day aren't complete.

`ReportFile` gets the report as a CSV or Excel file:

```go
file, err := streams.ReportFile(&audd.StreamReportOptions{From: start, To: end}, "xlsx")
if err != nil { log.Fatal(err) }
err = os.WriteFile(file.Filename, file.Content, 0o644)
if err != nil { log.Fatal(err) }
```

A report can cover up to 93 days, and `Plays` any number of days. The first
stored plays are from December 19, 2026, and plays are stored only while your
account has a callback URL (`https://audd.tech/empty/` is enough). With the
`*Context` forms, you can cancel a request or give it a deadline; the context
of `PlaysContext` is for all the requests of a loop together. The
[docs](https://docs.audd.io/streams#past-plays-and-airplay-reports) have all
the fields.

## Migrating from v0.x

The v0 flat methods (`RecognizeByUrl`, `AddStream`, `FindLyrics`, …) still
work as deprecated wrappers and will be removed in v2.0.0. The current API is
namespaced:

| v0 | v1 |
|---|---|
| `client.RecognizeByUrl(url, "apple_music", nil)` | `client.Recognize(url, &audd.RecognizeOptions{ReturnMetadata: "apple_music"})` |
| `client.RecognizeByFile(reader, "", nil)` | `client.Recognize(reader, nil)` |
| `client.AddStream(url, 7, "before", nil)` | `client.Streams().Add(audd.AddStreamRequest{URL: url, RadioID: 7, Callbacks: "before"})` |
| `client.FindLyrics(query, nil)` | `client.Advanced().FindLyrics(query)` |
| `client.SetCallbackUrl(url)` | `client.Streams().SetCallbackUrl(url, nil)` |
| `client.GetStreams()` | `client.Streams().List()` |
| `client.AddSongToCustomDB(id, src)` | `client.CustomCatalog().Add(id, src)` |

See [`examples/migration_v0_to_v1`](./examples/migration_v0_to_v1) for a
side-by-side runnable example.

## Custom catalog (advanced)

> [!WARNING]
> The custom-catalog endpoint is **not** music recognition. It adds songs to
> your account's **private fingerprint database**, so AudD's recognition can
> later identify *your own* tracks for *your account only*. If you intended
> to identify music, use `client.Recognize` (or `client.RecognizeEnterprise`
> for longer audio files) instead.

```go
err := client.CustomCatalog().Add(audioID, "/path/to/track.mp3")

songs, err := client.CustomCatalog().List()
for _, song := range songs {
    fmt.Println(song.AudioID, song.DurationMs)
}

err = client.CustomCatalog().Delete(audioID)
```

The formats and the limits are in the [documentation](https://docs.audd.io/upload_audio_endpoint).

Custom-catalog access requires a separate subscription. Contact api@audd.io
to get it enabled. With this access, `client.Recognize` searches your songs
instead of our music database.

## Advanced

`client.Advanced()` exposes the typed `FindLyrics(query)` method plus a
generic raw-method escape hatch for AudD endpoints not yet wrapped on this
SDK:

```go
body, err := client.Advanced().RawRequest("newMethodName", map[string]string{
    "param": "value",
})
```

## License & support

MIT — see [LICENSE](./LICENSE). Security policy: [SECURITY.md](./SECURITY.md).

Bug reports and PRs welcome. For account / API questions, email
api@audd.io.
