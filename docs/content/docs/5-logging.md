---
title: "5. Logging Integration"
weight: 5
---

# Logging Integration

The core Rays framework uses a centralized, `slog`-based logging mechanism with configurable handlers, formats,
colors, and per-package log levels. GORM, however, uses its own `gorm.io/gorm/logger.Interface`.

Rays ORM bridges GORM directly into Rays's `Logging` system **automatically** — preventing raw SQL statements and
GORM diagnostics from leaking to standard output as unformatted text, while keeping sensitive bound SQL parameters
redacted by default.

## Automatic Wiring

When you underscore-import `github.com/BeamFoundry/rays-orm` (which initializes `internal/autoconfig`), Rays ORM
automatically configures GORM's package-level default logger (`gorm.io/gorm/logger.Default`) using `slog-gorm`
backed by `rays.ApplicationContext().LoggerForPackage("gorm.io/gorm").Handler()`.

Because `LoggerForPackage("gorm.io/gorm")` returns a live proxy-backed `Logging` instance:

* **Zero boilerplate in `DBConfig`:** Any `gorm.Open(..., &gorm.Config{})` without an explicit `Logger` automatically
  uses the Rays-bridged `slog-gorm` logger.
* **Covers GORM internals too:** Global `gorm.io/gorm/logger.Default` calls (such as `schema.Parse` diagnostics) are
  also formatted and routed through Rays.
* **Live reconfiguration:** When the container boots, resets, or applies handler wrappers (such as OpenTelemetry log
  bridges via `WrapLoggingHandler`), GORM's logger automatically picks up the configured handler, format, color, source
  location, output writer, and log level.
* **Per-session `LogMode` support:** `LogMode` returns a new logger copy, so install it on a session with
  `db.Session(&gorm.Session{Logger: db.Logger.LogMode(gormlogger.Silent)})` (or `gormlogger.Error` / `gormlogger.Warn`)
  to cap or suppress logging for that session *before* SQL is rendered; `db.Debug()` installs `LogMode(gormlogger.Info)`
  on a new session to trace its queries.
  *(Calling `db.Logger.LogMode(...)` alone without attaching the returned logger to a `gorm.Session` does not affect subsequent queries.)*
* **Clean test output:** In Ginkgo test suites using `github.com/BeamFoundry/rays/pkg/testing`, GORM output is
  automatically directed to `GinkgoWriter` without setting `Logger` in each test's `gorm.Config{}`.

```go
package config

import (
    "gorm.io/driver/sqlite"
    "gorm.io/gorm"

    . "github.com/BeamFoundry/rays/pkg/core"
    . "github.com/BeamFoundry/rays/pkg/lang"
)

type DBConfig struct {
    Configuration
}

// No manual Logger configuration needed: gorm.Config{} uses Rays's "gorm.io/gorm" logger automatically
func (this *DBConfig) DB() (*gorm.DB, Error) {
    if db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{}); err == nil {
        return db, nil
    } else {
        return nil, NewErrorFrom(err)
    }
}

var _, _ = any(&DBConfig{}).(Stereotype)
```

## Configuring GORM Logging (`rays.gorm.logging` & `rays.logging.loggers`)

GORM logging is controlled through two complementary configuration blocks in `application.yaml`:

1. **`rays.logging.loggers["gorm.io/gorm"]`** — controls the **log level** (`TRACE`, `DEBUG`, `INFO`, `WARN`, `ERROR`, `FATAL`).
2. **`rays.gorm.logging`** — controls **GORM logger behavior** (slow-query threshold, parameter redaction, `ErrRecordNotFound`, and full query tracing).

### Default `rays.gorm.logging` Properties

| Property | Type | Default | Description |
| :--- | :--- | :--- | :--- |
| `slowThreshold` | `duration` | `200ms` | Queries taking longer than this duration log a slow-query warning at `WARN`. Set to `0s` to disable slow-query warnings. |
| `ignoreRecordNotFoundError` | `bool` | `true` | Suppresses `gorm.ErrRecordNotFound` errors in SQL trace logs. |
| `parameterizedQueries` | `bool` | `true` | **Secure by default:** implements GORM's `ParamsFilter` (and configures `gormlogger.RecorderParamsFilter` for `Scan` queries) so SQL logs keep `?` placeholders instead of interpolating bound parameter values. |
| `traceAll` | `bool` | `false` | Logs all executed SQL queries at `INFO` level (without needing `db.Debug()`). Requires `rays.logging.loggers["gorm.io/gorm"]` (or the global `rays.logging.level`) to be `INFO` or lower (`DEBUG`/`TRACE`) — a `WARN` or `ERROR` setting filters out `INFO` query traces even when `traceAll: true` or `db.Debug()` is active. |

```yaml
# config/application.yaml
rays:
  logging:
    level: INFO
    loggers:
      # Control GORM's log level independently (TRACE, DEBUG, INFO, WARN, ERROR, FATAL)
      gorm.io/gorm: WARN
      # Optional: control Rays ORM's own internal logs separately
      github.com/BeamFoundry/rays-orm/: INFO

  gorm:
    logging:
      slowThreshold: 200ms
      ignoreRecordNotFoundError: true
      parameterizedQueries: true
      traceAll: false
```

Prefix matching with a trailing slash (e.g. `gorm.io/: ERROR`) is also supported by Rays's logger matching rules, with
exact package keys (`gorm.io/gorm`) taking precedence over broader prefixes.

### Parameter Redaction & Development Profile Overrides

Because Rays routes GORM logs through your application's `slog` pipeline (which may forward structured records to
centralized log aggregators), **`parameterizedQueries` defaults to `true`**. Even when a query fails or triggers a
slow-query warning, bound parameter values (such as emails, tokens, or PII) are never interpolated into the logged
`query` field:

```text
# With parameterizedQueries: true (default)
query="SELECT * FROM `users` WHERE email = ? AND api_token = ?"
```

During local development, you can override this in a `dev` profile (`config/application-dev.yaml`) to render literal
SQL values and trace all queries. Ensure your `main.go` registers the `config/` directory with `ctx.AddConfigFS(...)`
and activates the `dev` profile with `ctx.SetActiveProfiles(...)` (for example from a `--profile` flag, as shown in
[Chapter 6: Testing & Environments](/rays-orm/docs/6-testing-environments/) and the Rays entrypoint guide):

```go
ctx := rays.ApplicationContext()
_ = ctx.AddConfigFS(os.DirFS("./config"))
_ = ctx.SetActiveProfiles([]string{"dev"})
```

```yaml
# config/application-dev.yaml
rays:
  logging:
    loggers:
      gorm.io/gorm: INFO
  gorm:
    logging:
      parameterizedQueries: false
      traceAll: true
```

And in production, you can raise the GORM log level to `ERROR` while keeping parameter redaction active:

```yaml
# config/application-prod.yaml
rays:
  logging:
    loggers:
      gorm.io/gorm: ERROR
```

## Customizing `slog-gorm` Options per Database

If you need custom `slog-gorm` options on a specific `*gorm.DB` (such as custom context attributes via
`WithContextValue` / `WithContextFunc`), pass an explicit `Logger` in `gorm.Config`. Inject `Environment` and use
`LoggerForPackage("gorm.io/gorm")` so the custom logger still respects your `rays.logging.loggers` configuration:

```go
package config

import (
    "time"

    sloggorm "github.com/orandin/slog-gorm"
    "gorm.io/driver/sqlite"
    "gorm.io/gorm"

    . "github.com/BeamFoundry/rays/pkg/core"
    . "github.com/BeamFoundry/rays/pkg/lang"
)

type DBConfig struct {
    Configuration
    env Environment `@:"Inject"`
}

func (this *DBConfig) DB() (*gorm.DB, Error) {
    gormLog := this.env.LoggerForPackage("gorm.io/gorm")

    db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{
        Logger: sloggorm.New(
            sloggorm.WithHandler(gormLog.Handler()),
            sloggorm.WithSlowThreshold(500*time.Millisecond),
        ),
    })
    if err != nil {
        return nil, NewErrorFrom(err)
    }
    return db, nil
}

var _, _ = any(&DBConfig{}).(Stereotype)
```

> Note: A raw `sloggorm.New(...)` logger does not implement `gorm.ParamsFilter` or `LogMode(gormlogger.Silent)`. Prefer
> `rays.gorm.logging` configuration when possible, or override `gorm.Config{Logger: gormlogger.Discard}` to silence a
> specific connection completely.
