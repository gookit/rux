# Changelog

## Unreleased

### Fixed

- **core**: `Context.Header` looked the key up in the header map directly, so `X-Request-ID` missed the canonical `X-Request-Id` stored by `net/http`. It uses `Header.Get` (case-insensitive) now
  ([#202](https://github.com/gookit/rux/pull/202)).
- **binding**: `HeaderBinder` passed every request header to the exact-name decoder, so a real request failed on headers without a field (`User-Agent`) and on canonical names such as `X-Request-Id`. Headers are matched to the struct fields case-insensitively and filtered to those with a matching field now, and the header slices are copied
  ([#201](https://github.com/gookit/rux/pull/201)).
- **core**: `BuildRequestURL.Build` appended the per-call parameters to the builder's own
  queries/params maps, so a later `Build()` reused the previous call's values. The maps are copied
  per call now
  ([#199](https://github.com/gookit/rux/pull/199)).
- **render**: package-level `Auto` marked `text/html` as handled without writing a body, so
  `Accept: text/html, application/json;q=0.8` returned nil and an empty response. It skips HTML now
  so it can select JSON, or returns the unsupported-type error when HTML is the only choice;
  template rendering through `Responder.Auto` is unchanged
  ([#198](https://github.com/gookit/rux/pull/198)).
- **render**: `Auto` compared each `Accept` value with the known MIME types, so `Accept: */*`
  (the default header of curl and many HTTP clients) failed with
  `no supported Accept type in [*/*]`. `*/*` now means the fallback type (`FallbackType` or
  `Options.ContentType`), and its position in the list still counts, so `application/json, */*;q=0.1`
  gives JSON ([#196](https://github.com/gookit/rux/pull/196)).

## v2.1.5 — 2026-12-04

### Fixed

- **core**: a route with an optional segment (`/posts[/{id}]`) is expanded into concrete paths that are
  registered in the trees but are not kept in the route list, so `Freeze` never merged the global
  middleware into their chains: `/posts` and `/posts/42` dispatched the route handlers without the
  global chain (auth, logging). The expanded routes get the same merge as the listed ones now
  ([#194](https://github.com/gookit/rux/pull/194)).

## v2.1.4 — 2026-10-30

### Fixed

- **core**: the lazy `Freeze` marked the router frozen before it had built the
  route chains, so concurrent first requests raced with it (`-race` reported a
  DATA RACE) and could run an unfinished chain. `Freeze` now publishes the
  frozen state only after the build is complete, and concurrent callers wait for it

### Changed

- **deps**: bump `github.com/gookit/goutil` to v0.8.6.

## v2.1.3 — 2026-10-08

### Fixed

- **core**: flushing a response after an explicit `WriteHeader` committed HTTP
  200 instead of the recorded status, and the following body write logged a
  superfluous `WriteHeader` warning. The deferred status is now sent before the
  underlying writer flushes; a writer that cannot flush still keeps its status
  deferred, so the handler can send an error response (#187)

## v2.1.2 — 2026-09-24

### Added

- **`binding`**: `RequestValidator`, an optional extension of `DataValidator` whose
  `ValidateRequest(r, obj)` also receives the request. `Auto`, the `Form` / `Query` /
  `Header` / `JSON` / `XML` binders and `Context.Validate` use it when installed, so a
  rule can inspect the raw request (an uploaded file, for example) instead of only the
  bound struct. `Validate(obj)` and the `*Values` / `*Bytes` helpers keep the
  struct-only path, and a validator that implements only `DataValidator` is unaffected
- **`binding`**: uploaded files are bound into struct fields now. `Auto` and
  `Form.Bind` fill `multipart.FileHeader` / `*multipart.FileHeader` fields (slices
  and arrays of either included) from a `multipart/form-data` request, plus the new
  `File` binder, `DecodeFiles` and `DecodeMultipart` for direct use. Field names
  follow the form value rules: the `form` tag (first comma part) or the field name,
  a dotted path for nested structs, flattened embedded structs and `-` to opt out

### Changed

- **`binding`**: `Auto` picks the binder from the parsed media type instead of a
  substring match on the raw header. A `+json` / `+xml` structured suffix now binds
  (`application/vnd.api+json`, `application/problem+json`, `application/atom+xml`),
  parameters are ignored as before, and a malformed header still reaches the right
  branch so the real parse error surfaces instead of `cannot auto binding`

### Fixed

- **`binding`**: a multipart request dropped its uploads (issue #186). `Auto` only
  handed `r.PostForm` to the value decoder, and `Form.Bind` bound nothing at all
  because `r.ParseForm()` ignores a multipart body
- **`binding`**: the validator now runs once, after both the form values and the
  uploads are bound, so a rule on a file field sees the file

## v2.1.1 — 2026-09-24

### Changed

- **core**: `Use` may be called at any point before the first request, not only
  before route registration. The global chain is merged when the router freezes, so
  a late `Use` also covers routes registered earlier (v1's retroactive behaviour),
  which removes the trap where a helper such as `server.MountHealthChecks()`
  registered routes and made a later `Use` panic. Registering middleware after the
  first request still panics, and note that `Use` inside a `Group` closure is
  global rather than group-scoped.

### Documentation

- middleware ordering (including route-registering helpers) and the `pkg/sse`
  defaults (`SendConnected=true`, `KeepaliveInterval=0`, `Hooks=nil`) are spelled
  out in both READMEs, the package docs and the migration guide

## v2.1.0 — 2026-09-23

### Added

- **core**: `Bind` / `ServeListener` / `Listener` / `ListenAddr` / `ListenPort`, so
  the router reports the address it actually bound (an OS-assigned `:0` included)
  and can serve on a caller-owned listener
- **core**: `Group` value form: `r.NewGroup("/api", auth())` returns a `*Group` with
  the verb shortcuts, `Add` / `AddNamed` / `Any`, `Use` and the static helpers. The
  closure form is unchanged and both share one registration path
- **core**: value-taking options `WithStrictLastSlash` / `WithEncodedPath` /
  `WithMethodNotAllowed` / `WithFallbackRoute`; the enable-only names stay as aliases
- **`server`**: `ListenAddr` / `ListenPort` / `LocalURL` / `IsListening` /
  `WaitListening` plus `SetListener` / `ServeListener` / `Listener`. The resolved
  address is reflected into `Addr` / `Host` / `Port`, and `LocalURL` maps wildcard
  binds (`:0`, `0.0.0.0:0`, `[::]:0`) onto `127.0.0.1` for browser/`--open` use
- **`handlers`**: `ParamRegex(name, pattern)`, a route middleware that replaces v1's
  inline regex constraints (`{id:\d+}`) and matches the whole parameter value

### Changed

- **core**: 404 and 405 responses now run the global middleware chain, so auth,
  security headers and request logging also cover unmatched paths and method
  mismatches. `NotFound` / `NotAllowed` chains are composed at freeze time, so they
  must be registered before the first request
- **`server`**: `Run` waits for the real bind instead of sleeping 50 ms, so
  `PostStart` hooks always observe the resolved address

### Fixed

- **`server` / `pkg/sse`**: long-lived responses (SSE, WebSocket, large downloads)
  are no longer cut by `WriteTimeout`. `sse.Stream` / `StreamWith` clear the write
  deadline of their own response through `http.ResponseController`
- **`pkg/sse`**: a response writer without `Flusher` now returns
  `ErrFlushNotSupported` instead of panicking inside `Flush`; non-ASCII event data
  is no longer garbled (#185)
- **core**: `StaticDir` / `StaticFS` inside a group stripped the un-prefixed URL and
  answered 404
- **core**: the response writer exposes `Unwrap` (so `http.ResponseController`
  reaches the real writer) and `Hijack` reports a missing `http.Hijacker` instead of
  panicking
- **core**: `Err()` and the listen state are mutex-guarded; they used to race the
  `Listen` goroutine

### Tooling

- `_examples/serve` escapes the request path it echoes, and the `_benchmarks` chi /
  gorilla fixtures answer with a constant body, which clears the CodeQL
  `go/reflected-xss` false positive that was attributed to the framework's response
  writer
- `_examples/go.mod` refreshed; it had been stale since rux moved to goutil 0.8.0

## v2.0.2 — 2026-06-19

- **core**: flush the recorded status before `Hijack`, so a WebSocket 101 handshake
  reaches the client
- **`binding`**: drop the direct `validate` dependency

## v2.0.1 — 2026-06-02

- dependency, test-helper and deployment chores only

## v2.0.0 — 2026-05-18 (Breaking Changes)

Clean-room rewrite focused on extreme performance, with new built-in
modules for production server hosting, response rendering, and
Server-Sent Events. See [docs/MIGRATION-v1-to-v2.md](docs/MIGRATION-v1-to-v2.md)
for the complete v1 → v2 breaking-change list.

### Module path

- `github.com/gookit/rux/v2` (semver requires the `/v2` suffix for v2+).

### Added — core router

- Per-method radix tree (`[9]*radixTree`) and per-method static map
  (`[9]map[path]*Route`) — no string concat per request
- Inline `Params [16]Param` in `Context` for zero-allocation parameter
  passing on the hot path
- `Router.Freeze()` for explicit read-only mode; auto-triggered on the
  first `ServeHTTP` call
- Lock-free hot path (no mutex on serving)
- HEAD requests automatically mirror GET routes at freeze time
- Pre-merged middleware chains (no per-request `append`)
- Cookie helpers on `Context`: `Cookie` / `SetCookie` / `FastSetCookie` /
  `DelCookie`
- `FastSetCookie(name, value, maxAge, opts ...func(*http.Cookie))` —
  variadic option callbacks let HTTPS callers flip Secure / SameSite /
  any other cookie field without falling back to the long `SetCookie`
  signature
- `Context.Bind` / `ShouldBind` / `MustBind` / `AutoBind` /
  `BindForm` / `BindJSON` / `BindXML`
- Routes dumped on startup when running in debug mode (via `Server.Run`)

### Added — `server/` package

Production-ready HTTP server wrapping a `Router`:

- Sane defaults: `ReadHeaderTimeout=2s`, `ReadTimeout=10s`,
  `WriteTimeout=30s`, `IdleTimeout=120s`, `ShutdownTimeout=25s`,
  `DrainDelay=5s`, `MaxHeaderBytes=1 MiB`
- Lifecycle hooks: `PreStart` / `PostStart` / `PreShutdown` /
  `PostShutdown` (each a `[]func(ctx) error`)
- Graceful shutdown via `SIGINT` / `SIGTERM` (configurable
  `StopSignals`) or programmatic `Stop()`
- Drain mode flips `/readyz` to 503 → waits `DrainDelay` → bounded
  `http.Server.Shutdown` within `ShutdownTimeout`
- `MountHealthChecks()` adds `GET /healthz` (liveness) + `GET /readyz`
  (readiness, supports custom `ReadyChecks`)
- Optional TLS via `TLSCertFile` / `TLSKeyFile`
- TLS-less echo / debug server pre-mounted: `server.NewEchoServer()`

### Added — `server/` echo server (httpbin-style)

Single entry-point HTTP debug server, useful for client integration
tests and `/debug` subtrees in real apps:

| Method | Path | Behavior |
|---|---|---|
| GET    | `/` | HTML index of all endpoints |
| ANY    | `/anything[/*path]` | Echo full request (method, headers, query, form, JSON) |
| GET    | `/get`, POST `/post`, PUT `/put`, PATCH `/patch`, DELETE `/delete` | Method-locked; wrong verb → 405 with `Allow` |
| GET    | `/headers`, `/ip`, `/user-agent` | Inspection helpers |
| ANY    | `/status/{code}` | Reply with given status |
| GET    | `/delay/{seconds}` | Sleep then echo (capped at 10s) |
| GET    | `/redirect/{n}` | Countdown 302 chain |
| GET    | `/cookies[/set/{name}/{value}]` | Cookie inspect / set |
| GET    | `/basic-auth/{user}/{passwd}` | Basic-auth check |
| GET    | `/bytes/{n}` | N random bytes (capped at 100 KB) |
| GET    | `/uuid` | RFC 4122 v4 UUID |
| GET    | `/download/{filename}` | Synthesize content (`?size=`, `?type=bin\|text\|json`, `?inline=1`) |
| POST   | `/upload` | multipart upload, replies with per-file `{filename,size,mime,sha256}` |
| ANY    | `/*path` | Catch-all echo for unmatched paths |

Mount into an existing router via `server.MountEchoRoutes(r)`.

### Added — `pkg/render` package

Stateless helpers + a `Responder` aggregator that absorbs the
[gookit/respond](https://github.com/gookit/respond) API surface without
pulling in `easytpl`:

- Stateless: `JSON` / `JSONIndented` / `JSONP` / `XML` / `XMLPretty` /
  `Text` / `Plain` / `HTML` / `HTMLBytes` / `TextBytes` / `Blob` / `Auto`
- `Responder` type with status-aware methods: `JSON / XML / Text /
  JSONP / HTML / HTMLString / HTMLText / Binary / Content / NoContent /
  Auto`, plus `Options{JSONIndent, JSONPrefix, XMLIndent, XMLPrefix,
  Charset, AddCharset, ContentType}`
- `TemplateRenderer` interface — engine-agnostic; plug in any HTML
  template engine (easytpl, std `html/template`, etc.) via
  `SetTemplateRenderer`. Optional `TemplateLoader` sub-interface for
  `LoadGlob` / `LoadFiles`
- Package-level proxies on a default Responder: `JSONStatus`,
  `XMLStatus`, `TextStatus`, `HTMLStatus`, `HTMLStringStatus`,
  `HTMLTextStatus`, `JSONPStatus`, `BinaryStatus`, `ContentStatus`,
  `EmptyStatus`, `AutoStatus`

### Added — `pkg/sse` package

Server-Sent Events helper with lifecycle hooks and a keyed-push Hub:

- `sse.Stream(c, hooks, producer)` — common-case entry; emits a
  default `: connected\n\n` comment frame
- `sse.StreamWith(c, opts, producer)` — full options surface:
  `SendConnected` (default true), `KeepaliveInterval` (background
  `: keepalive\n\n` ticker)
- `sse.Hooks{OnConnect, OnDisconnect, OnSend, OnError}` — all
  nil-safe; `OnConnect` runs before SSE headers, so it can write a
  custom 4xx response (e.g. `http.Error(c.Resp, ..., 401)`)
- `sse.Event{ID, Name, Data, Retry}` with spec-compliant multi-line
  data encoding
- `sse.NewHub(bufSize)` — in-memory registry keyed by user-supplied ID,
  multi-connection-per-id (multi-tab fan-out), non-blocking
  per-client buffer with `dropped` counter, optional `SetOnDrop` hook,
  `Send` / `Broadcast` / `Count` / `IDs` / `Has`
- `sse.HubProducer(hub, id)` — drops in as the producer for `Stream`,
  handles register / drain / unregister

### Changed

- `Match` returns `(*Route, []Param, bool)` instead of `*MatchResult`
- `Route.handler` + `Route.handlers` unified into `Route.chain`
- `Use()` must be called before any route registration (panics otherwise)
- Static routes stored in `[9]map[path]*Route`
- Implementation moved to `internal/core/`; root `rux` package is a
  public-API shim (type aliases + helpers)
- Echo server method-locked endpoints (`/get`, `/post`, `/put`,
  `/patch`, `/delete`) now return **405 with `Allow` header** on wrong
  verb, matching httpbin semantics, instead of falling through to the
  `/*path` catch-all

### Removed

- Regex parameter support `{id:\d+}` — use validation middleware
  inside handlers instead
- `MatchResult`, `QuickMatch`, `ReleaseMatchResult`
- `EnableCaching`, `MaxNumCaches` (LRU cache)
- `fastrux/` subpackage (folded into the main package)
- `pkg/websocket` stub (no implementation was ever provided; use
  `github.com/gorilla/websocket` or similar directly with rux's
  hijack support)
- `_examples/proxyreq` (was a textbook SSRF demo)
- `_examples/fastrux` (folded into main router)

### Fixed

- `pkg/render.Auto` had a fall-through bug on `Accept: application/xml`
  (empty `case MIMEXML:` body silently returned "not supported"); now
  combined with `MIMEXML2`
- `Responder.Content` set `Content-Type` after `WriteHeader`, so the
  header was silently lost upstream (fixed during the `respond` merge)
- `Responder.Data` ignored its `contentType` parameter (fixed during
  the merge)
- CodeQL alerts addressed before release:
  - `/user/{id}` benchmark handlers (gin / gorilla-mux / chi) set
    `Content-Type: text/plain` + `X-Content-Type-Options: nosniff`
    so reflected ids can't trigger browser sniffing → XSS
  - Echo server `make([]byte, n)` sites centralized through
    `clampSize` so the upper bound is visible to static analyzers
  - `FastSetCookie` Secure=false documented as intentional (HTTP
    dev-friendly default); HTTPS callers steered to the new variadic
    opts
  - SSRF example program deleted (see Removed)

### Performance (vs v1.x — measured)

Measured under Docker `golang:1.25` (linux/amd64) on AMD Ryzen 7 5800H,
5 iterations per benchmark. Both versions exercise `ServeHTTP` end-to-end.

| Scenario          | v1.x ns/op | v2 ns/op | speedup | v1 allocs/op | v2 allocs/op |
|-------------------|-----------:|---------:|--------:|-------------:|-------------:|
| Static route      |        863 |       82 |  ~10.5× |            4 |        **0** |
| + 2 middleware    |        786 |      101 |   ~7.8× |            5 |        **0** |
| 5-param dynamic   |       1531 |      254 |   ~6.0× |            7 |        **0** |
| Wildcard (`Any`)  |        715 |       86 |   ~8.4× |            4 |        **0** |
| 404 (1 route)     |       1194 |       91 |  ~13.1× |            0 |            0 |
| 404 (8 routes)    |       1581 |      122 |  ~13.0× |            3 |        **0** |

Geomean latency: **−89.4%** (≈9.4× speedup). All routes that previously
allocated now serve with **zero heap allocations** on the hot path
(Context is reused via `sync.Pool`; params live inline in Context).

Higher throughput is achievable on bare-metal Linux without the Docker
virtualization layer; the numbers above use containerized measurements
because that's the most reproducible setup.

See `_benchmarks/v1-vs-v2-benchstat.txt` for the full benchstat output
(p-values, sample counts, reproduction commands).

### Test coverage

| Package | Coverage |
|---|---:|
| `internal/util` | 100.0% |
| `pkg/pprof` | 100.0% |
| `internal/core` | 95.4% |
| `pkg/binding` | 92.9% |
| `pkg/render` | 90.1% |
| `server` | 87.0% |
| `pkg/sse` | 82.5% |

### Documentation

- `docs/MIGRATION-v1-to-v2.md` — complete breaking-change list
- `docs/echo-server.md` — endpoint catalogue + curl recipes for the
  echo server
- `_examples/echo-server/`, `_examples/sse-server/`, `_examples/graceful/`,
  `_examples/multiport/`, `_examples/pprof/`, `_examples/serve/`,
  `_examples/simplebench/` — full runnable examples
- README & README.zh-CN restructured: "Routing & request handling" +
  "Built-in batteries" sections enumerate the new modules
