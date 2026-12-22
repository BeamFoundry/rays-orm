---
title: "5. Logging Integration"
weight: 5
---

# Logging Integration

The core Rays framework uses a centralized, `slog`-based logging mechanism with configurable handlers, formats,
colors, and per-package log levels. GORM, however, uses its own `gorm.io/gorm/logger.Interface`.

Rays ORM bridges GORM directly into Rays's `Logging` system **automatically** — preventing raw SQL statements and
GORM diagnostics from leaking to standard output as unformatted text.

## Automatic Wiring

When you underscore-import `github.com/BeamFoundry/rays-orm` (which initializes `internal/autoconfig`), Rays ORM
automatically configures GORM's package-level default logger during package initialization:

```go
gormlogger.Default = sloggorm.New(
    sloggorm.WithHandler(
        rays.ApplicationContext().LoggerForPackage("gorm.io/gorm").Handler(),
    ),
)
```

Because `LoggerForPackage("gorm.io/gorm")` returns a live proxy-backed `Logging` instance:

* **Zero boilerplate in `DBConfig`:** Any `gorm.Open(..., &gorm.Config{})` without an explicit `Logger` automatically
  uses the Rays-bridged `slog-gorm` logger.
* **Covers GORM internals too:** Global `gorm.io/gorm/logger.Default` calls (such as `schema.Parse` diagnostics) are
  also formatted and routed through Rays.
* **Live reconfiguration:** When the container boots, resets, or applies handler wrappers (such as OpenTelemetry log
  bridges via `WrapLoggingHandler`), GORM's logger automatically picks up the configured handler, format, color, source
  location, output writer, and log level.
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

> By default, `slog-gorm` ignores `gorm.ErrRecordNotFound`, logs SQL errors at `ERROR`, slow queries at `WARN`, and
> traced statements at `INFO`.

## Configuring the GORM Log Level (`gorm.io/gorm`)

Because GORM is registered under the `"gorm.io/gorm"` package key, you can control GORM's log level independently from
your application's global level in `application.yaml` (or profile-specific files like `application-prod.yaml`) under
`rays.logging.loggers`:

```yaml
rays:
  logging:
    level: INFO
    loggers:
      # Control GORM's log level independently (TRACE, DEBUG, INFO, WARN, ERROR, FATAL)
      gorm.io/gorm: WARN
      # Optional: control Rays ORM's own internal logs separately
      github.com/BeamFoundry/rays-orm/: INFO
```

Prefix matching with a trailing slash (e.g. `gorm.io/: ERROR`) is also supported by Rays's logger matching rules, with
exact package keys (`gorm.io/gorm`) taking precedence over broader prefixes.

For example, to silence GORM warnings in production while keeping SQL errors visible:

```yaml
# config/application-prod.yaml
rays:
  logging:
    loggers:
      gorm.io/gorm: ERROR
```

## Customizing `slog-gorm` Options per Database

If you need custom `slog-gorm` options on a specific `*gorm.DB` (such as a custom slow-query threshold, logging
`ErrRecordNotFound`, or tracing all queries), pass an explicit `Logger` in `gorm.Config`. Inject `Environment` and use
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
            sloggorm.WithSlowThreshold(200*time.Millisecond),
            sloggorm.WithTraceAll(),
        ),
    })
    if err != nil {
        return nil, NewErrorFrom(err)
    }
    return db, nil
}

var _, _ = any(&DBConfig{}).(Stereotype)
```

You can also override `gorm.Config{Logger: ...}` with any custom `gorm.io/gorm/logger.Interface` implementation (for
example, `gormlogger.Discard`) if you want to bypass `slog-gorm` entirely for a given connection.
