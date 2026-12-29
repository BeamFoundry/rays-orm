# AGENTS.md

Guidance for AI coding agents and developers working on **BeamFoundry Rays ORM** (`github.com/BeamFoundry/rays-orm`).

## Project Overview

**Rays ORM** is the official GORM database integration for the **BeamFoundry Rays** IoC framework. It provides:

- **Auto-generated repository query methods** inspired by Spring Data JPA (parsed at container startup from `func` fields on structs embedding `OrmRepository[T, ID]`).
- **Goroutine-local (`ThreadLocal`) transactions** backed by `github.com/timandy/routine` and coordinated through Rays's core `TransactionManager`, including multi-database routing by entity/repository type or runtime `context.Context`.
- **Automatic GORM-to-Rays `slog` logging** via `slog-gorm`, with SQL parameter redaction enabled by default.
- **Composable `OrmQueryFunc` helpers** (`pkg/util`) for pagination, limits/offsets, preloads, joins, ordering, projections, and unscoped queries.
- **Repository-level caching** via `github.com/BeamFoundry/rays-cache` (`pkg/repo`): opt-in `Cacheable` entity/query caching, standalone `@:"CacheEvict"` triggers, and Rays `TransactionManager` `AfterCommit` coordination.
- **Optional OpenTelemetry auto-configuration** in the separate `pkg/contrib/otel` Go module.

- **Go version:** `1.27.2`
- **Core dependencies:** `github.com/BeamFoundry/rays` (`v0.6.0-rc.5`), `github.com/BeamFoundry/rays-cache` (`v0.1.0-rc.1`), `gorm.io/gorm`, `github.com/timandy/routine`, `github.com/orandin/slog-gorm`.

## Repository Layout

This is a **multi-module Go repository** (plus a Hugo documentation site):

```text
.
├── rays_orm.go                      # Root entrypoint (package rays_orm); blank-import registers internal/autoconfig
├── internal/autoconfig/
│   ├── autoconfig.go                # GormConfiguration: registers Prototype GormTransactional (ConditionalOnMissingBeam)
│   ├── logger.go                    # Bridges gormlogger.Default & Recorder to Rays LoggerForPackage("gorm.io/gorm")
│   ├── config/gorm.yaml             # Embedded default rays.gorm.logging YAML configuration
│   └── autoconfig_test.go           # Ginkgo specs for autoconfig and GORM logging bridge
├── pkg/core/
│   ├── repository.go                # OrmRepository[T, K], OrmRepositoryInterface, GormTransactional, resolver & ctx helpers
│   ├── cache.go                     # GORM schema PK extractor & standalone @:"CacheEvict" helpers for rays-cache/pkg/repo
│   ├── query_builder.go             # Method-name parser, GORM schema discovery, validation, reflect.MakeFunc binding
│   ├── query.go                     # DNF WHERE builder, correlated EXISTS/scalar ORDER BY subqueries, SELECT alias sync
│   ├── core_suite_test.go           # Ginkgo repository/CRUD/transaction/multi-DB tests
│   ├── cache_test.go                # Ginkgo repository caching, eviction, tx-awareness, and fail-fast tests
│   ├── cache_internal_test.go       # White-box unit tests (package core) for PK extraction & standalone evict helpers
│   ├── relationship_query_test.go   # Ginkgo relationship filtering, ordering, soft-delete, alias, and edge-case tests
│   └── query_internal_test.go       # White-box unit tests (package core) for low-level SQL/clause/builder paths
├── pkg/tx/
│   ├── transaction_manager.go       # GormTransactionalManager: ThreadLocal map[*gorm.DB]*gorm.DB, lazy enlistment
│   └── transaction_manager_test.go  # Ginkgo specs for GormTransactionalManager
├── pkg/util/
│   ├── query_func.go                # Built-in OrmQueryFunc helpers (Paginate, WithLimit, WithPreload, Combine, etc.)
│   └── query_func_test.go           # Ginkgo specs for query helpers
├── pkg/contrib/otel/                # Independent Go module: github.com/BeamFoundry/rays-orm/pkg/contrib/otel
│   ├── go.mod / go.sum
│   ├── otel.go                      # GormOtelAutoConfiguration & GormOtelCustomizer
│   └── otel_test.go                 # Ginkgo specs for OTel instrumentation
├── docs/                            # Hugo site (hugo-book theme); source in docs/content/docs/
├── scripts/
│   ├── check-coverage.awk           # Enforces exact 100% statement coverage (no rounding)
│   └── release-preflight.sh         # Pre-release / release verification across main and next branches
├── Makefile                         # Primary dev, lint, test, coverage, cross-build, and release entrypoints
└── .golangci.yml                    # golangci-lint v2 configuration (shared by root and pkg/contrib/otel)
```

## Architecture & Key Internals

### 1. Auto-Configuration & Logging (`rays_orm.go`, `internal/autoconfig`)

- Consumers blank-import `_ "github.com/BeamFoundry/rays-orm"`, which triggers `internal/autoconfig`'s `init()` and registers its Beams:
  - **`GormConfiguration`** exposes a Prototype `GormTransactional` method guarded by `ConditionalOnMissingBeam`, returning `GormTransactionalManager{}.New()`. Any custom `GormTransactional` Beam registered by the user takes precedence.
  - **`GormLoggingProperties`** (`ConfigurationProperties` bound to `rays.gorm.logging`) registers the embedded `config/gorm.yaml` defaults and applies updates in `PostConstruct()`, restoring secure baseline defaults in `PreDestroy()`.
  - **`gormSlogLogger`** wraps `slog-gorm` backed by `rays.ApplicationContext().LoggerForPackage("gorm.io/gorm").Handler()`. It replaces `gormlogger.Default`, `gormlogger.Recorder.Interface` (at `Warn`), and `gormlogger.RecorderParamsFilter`. It implements `gorm.ParamsFilter` (`parameterizedQueries: true` by default) and enforces per-session `LogMode` ceilings (`Silent`, `Error`, `Warn`, `Info`) before invoking `fc()` to render SQL.

### 2. Repository & Auto-Generated Queries (`pkg/core`)

- **`OrmRepository[T, K]`** embeds Rays `Repository`, injects `TransactionManager`, `GormTransactional`, `Logging`, and optional `map[string]cachecore.CacheManager` (using a pure-pointer `map` rather than `Optional[...]` so embedding repository structs keep optimal `govet` `fieldalignment`), and provides CRUD methods (`Query`, `FindById`, `Delete`, `DeleteById`, `Save`, `SaveAll`), `EntityType() reflect.Type`, and `Cache() *repo.RepositoryCache[T, K]`.
- **Repository-level caching (`pkg/core/cache.go`, `pkg/core/repository.go`):**
  - Opt-in by embedding `cachecore.Cacheable` (`github.com/BeamFoundry/rays-cache/pkg/core`) in a repository struct. Repositories without `Cacheable` have `Cache() == nil` and incur zero overhead.
  - `PostConstruct` parses `repo.ParseRepoMetadata` up front and fails fast on malformed tags, cache initialization/wrapping errors, invalid standalone `@:"CacheEvict"` signatures, or combining `Cacheable` with `GormTransactionalResolver` (preventing cross-tenant cache leaks). If `Cacheable` is embedded with no `CacheManager` Beam present, it logs a warning and runs uncached (still binding standalone `@:"CacheEvict"` fields to no-ops).
  - Primary keys are extracted automatically from GORM's `schema.PrimaryFields` (single PK, including pointer PK unwrapping; composite or zero PKs return `false` and fall back safely to invalidation).
  - `FindById` uses `EntityCache().GetOrLoad` directly (bypassing when `TxAware && txManager.IsActive()`) so genuine `gorm.ErrRecordNotFound` misses support `CacheNil` while DB errors are wrapped in `dbLoadError` (never negative-cached, never double-queried), and cache backend failures fall back to the DB.
  - Derived query functions are wrapped via `RepositoryCache.WrapQueryFunc` (except non-evict `*gorm.DB`-returning query builders, which are never cached; `Stream[T]`, `@:"CacheSkip"`, and dynamic `...OrmQueryFunc` calls are bypassed by `WrapQueryFunc`). Standalone `@:"CacheEvict"` `func` fields (`func(...)` or `func(...) Error`) are bound to no-op base functions wrapped with `WrapQueryFunc`.
- **Dynamic query binding:** During `PostConstruct(parent any)`, `OrmRepository` scans all `func` fields on the embedding repository struct, parses and validates each via `gormQueryBuilder[T, ID].Build`, unprotects unexported fields with `UnprotectValue`, and assigns a generated function via `reflect.MakeFunc`.
  - Note: If `Build` returns an error for a field, `PostConstruct` logs it (`err.LogError()`) and continues without binding that field (leaving it `nil`).
- **Method grammar:** `[Find|Query|List|Stream][Subject]By[Conditions][OrderBy[SortRules]]`
  - Supported operators: implicit/`Is`/`Equals` (`=`), `Not` (`<>`), `GreaterThan`/`After` (`>`), `LessThan`/`Before` (`<`), `GreaterThanOrEqual` (`>=`), `LessThanOrEqual` (`<=`), `IsNull`/`Null`, `IsNotNull`/`NotNull`, `Between`, `Like`, `NotLike`, `In`, `NotIn`.
  - Optional trailing `...OrmQueryFunc` parameter is supported.
  - Allowed first return types: `*T`, `[]T`, `Optional[*T]`, `Stream[T]`, `*gorm.DB`, with an optional second `lang.Error` return value.
  - Schema discovery uses `gorm.io/gorm/schema.Parse` (including embedded structs, `embeddedPrefix`, custom column names, and relationships up to `maxRelationDepth = 10`, with a fallback pass for naming-strategy-dependent foreign keys).
- **SQL generation (`pkg/core/query.go`):**
  - Conditions are grouped in **Disjunctive Normal Form** (`OR` of `AND` branches).
  - Relationship predicates compile to correlated `EXISTS` / `NOT EXISTS` subqueries so parent rows are never duplicated. Multiple `AND` predicates on the same relation path share one `relationGroup` (matching the same child record).
  - 1-to-1 `OrderBy` compiles to a correlated scalar subquery (`TOP 1` on `sqlserver`, `LIMIT 1` otherwise) with deterministic PK tie-breakers. Ordering by to-many relationships (`HasMany`, `Many2Many`) is rejected at build time.
  - Child and `Many2Many` join-table `schema.QueryClauses` (including `gorm.DeletedAt` soft deletes) are extracted and applied automatically unless `Unscoped` is active; unsupported custom `QueryClauses` fail with `UnsupportedQueryClauseError`.
  - `installSelectAliasSync` wraps `ClauseBuilders["SELECT"]` on a per-query session so `FROM`/`TableExpr` aliases stay synchronized with GORM-generated `SELECT` columns and destination-PK `WHERE` predicates.
  - Single-row return types (`*T`, `Optional[*T]`) append `LIMIT 1`, primary-key ordering (`appendPK`), and execute `.Take(&t)`.

### 3. ThreadLocal Transactions & Multi-DB Routing (`pkg/tx`, `pkg/core`)

- **Important architectural split:**
  - **Application services** inject Rays core `TransactionManager` (`github.com/BeamFoundry/rays/pkg/core`) to manage transactions (`Transactional`, `Start`/`Commit`/`Rollback`/`End`) and bind goroutine-local context (`SetContext`/`ClearContext`).
  - **Repositories** use `GormTransactional` (`Transactional[gorm.DB]`), implemented by `GormTransactionalManager` in `pkg/tx`.
  - *(Note: `README.md` contains an older example referencing `GormTransactional.Transactional(ctx, ...)`; `docs/content/docs/4-transactions.md` and `pkg/tx/transaction_manager.go` are the source of truth.)*
- `GormTransactionalManager` stores active transactions in `routine.NewThreadLocal[map[*gorm.DB]*gorm.DB]()` keyed by `*gorm.DB` driver pointer:
  - Repositories sharing a `*gorm.DB` driver automatically share the active SQL transaction on that goroutine.
  - Repositories using distinct `*gorm.DB` drivers enlist independently into `TransactionManager` (best-effort multi-DB coordination, not 2PC).
  - `Get()` always attaches `txManager.GetContext()` via `WithContext(...)`, lazily enlists when `txManager.IsActive()` is true, and surfaces enlistment errors via `db.AddError(err)`.
- **Multi-DB helpers in `pkg/core`:**
  - Type splitting: `OrmEntityTypeFromContext(ctx)` and `OrmRepositoryTypeFromContext(ctx)` inspect the target repository/entity inside a Prototype `DB(ctx context.Context) *gorm.DB` provider.
  - Context splitting (multi-tenancy): Repositories can implement `GormTransactionalResolver` (`GormTransactional(ctx context.Context) GormTransactional`), typically backed by `Foundry[GormTransactional]`. `OrmRepository` caches resolved instances per goroutine in `txCache` when the context type is comparable.

### 4. Query Helpers (`pkg/util`)

- All helpers return `OrmQueryFunc` (`func(*gorm.DB) *gorm.DB`) and are composable via `Combine(...)`.
- Notable semantics:
  - `Paginate(page, pageSize)` is 1-indexed, defaults non-positive values (`page = 1`, `pageSize = DefaultPageSize` = `10`), cancels prior offsets when `offset == 0` via `Offset(-1)`, and guards against `int` overflow by attaching `PaginationOverflowError` on a cloned `db.Session(&gorm.Session{})` (without poisoning the caller's `*gorm.DB`).
  - `WithLimit(0)` explicitly sets the `LIMIT` clause pointer to `0` so combining scopes enforces zero rows.
  - `WithOffset(0)` calls `db.Offset(-1)` to cancel previously chained offsets.

### 5. OpenTelemetry Submodule (`pkg/contrib/otel`)

- Separate Go module (`github.com/BeamFoundry/rays-orm/pkg/contrib/otel`) to keep OTel dependencies out of the root module.
- `GormOtelAutoConfiguration` instruments every injected `[]*gorm.DB` Beam with `gorm.io/plugin/opentelemetry/tracing` in `PostConstruct()`, reading `rays.orm.otel` config keys (`dbSystem`, `withoutMetrics`, `withoutQueryVariables`, `withoutServerAddress`, `recordStackTrace`), applying the container's `Optional[oteltrace.TracerProvider]`, invoking any injected `GormOtelCustomizer` Beams, and skipping duplicate registration when two `*gorm.DB` beams share the same plugin instance.

## Build, Lint & Test Commands

Always prefer `Makefile` targets over raw `go test ./...` because the repository has two Go modules (`root` and `pkg/contrib/otel`) and strict coverage/linting gates:

| Command | Purpose |
| :--- | :--- |
| `make validate` | **Primary local verification loop:** runs `pre-commit` (`go fix`, `golangci-lint fmt`), `vet`, `mod-check`, `lint`, and silent `test` on both modules. |
| `make check` (or `make all`) | Read-only quality gate suite: `vet`, `fmt-check`, `fix-check`, `mod-check`, `lint`, `test`. |
| `make test` | Runs Ginkgo v2 with `--race --covermode=atomic` on root and `pkg/contrib/otel`, enforcing **exact 100% statement coverage** via `scripts/check-coverage.awk`. |
| `make coverage` | Prints per-function coverage reports for both modules (regenerating profiles if stale). |
| `make lint` | Runs `golangci-lint run` with `.golangci.yml` on both modules. |
| `make pre-commit` | Mutating source normalization: `make fix` (`go fix ./...`) followed by `make fmt` (`golangci-lint fmt`). |
| `make tidy` | Runs `go mod tidy` in both modules. |
| `make build-check` | Cross-compiles both modules with `CGO_ENABLED=0 GOWORK=off` for `linux/amd64`, `darwin/arm64`, and `windows/amd64`. |
| `make vulncheck` | Runs `govulncheck` across both modules (requires network). |
| `make clean` | Removes generated coverage files. |
| `make prerelease` / `make release` | Runs `scripts/release-preflight.sh` (verifies git branch, clean tree, remote sync, `main`→`next` cherry-pick sync, `go.mod` non-regression, `check`, `build-check`, `vulncheck`). |

> **Workspace note:** `mod-check`, `build-check`, `vulncheck`, and `release-preflight.sh` set `GOWORK=off` so ambient `go.work` files do not mask module boundary or dependency issues.

## Coding Standards & Conventions

### Formatting & Linting (`.golangci.yml`, `.editorconfig`)

- **Indentation:** Tabs in `.go` and `Makefile`; 2 spaces in `.yml`, `.yaml`, `.json`, `.md`; LF line endings.
- **Formatters:** `gofmt`, `gofumpt` (with `extra.group-params: true`), and `goimports`. Run `make fmt` or `make pre-commit`.
- **Key enabled linters to keep in mind:**
  - `govet` with `enable-all: true` (includes `fieldalignment`—order struct fields by descending alignment size, or annotate test-only entity structs with `//nolint:govet // ...` where field order matters).
  - `grouper`: single grouped `import (...)` block per file.
  - `forbidigo`: `print`, `println`, `fmt.Print*` are forbidden.
  - `wrapcheck`: external errors must be wrapped (packages matching `github.com/BeamFoundry/*` are ignored).
  - `nolintlint`: every `//nolint:<linter>` directive **must** name specific linter(s) and include an explanation (`//nolint:revive // reason`).
  - `exhaustive`, `errorlint`, `gosec`, `gocritic`, `revive` (nearly all rules enabled; `dot-imports` and `receiver-naming` are intentionally disabled), `staticcheck`, `ginkgolinter`, `sloglint`, `loggercheck`, `unparam`, `unconvert`, `misspell` (US English).

### Project-Specific Go Idioms

- **Dot imports:** Idiomatic in this codebase for Rays / Rays ORM core packages (`. "github.com/BeamFoundry/rays/pkg/core"`, `. "github.com/BeamFoundry/rays/pkg/lang"`, `. "github.com/BeamFoundry/rays-orm/pkg/core"`, etc.).
- **Method receivers:** Consistently named `this` across packages.
- **Rays Stereotypes & errors:** Register stereotypes with a compile-time assertion (`var _, _ = any(&MyType{}).(Stereotype)`), use `@:"Inject"` tags for DI, and return Rays `lang.Error` (`NewError`, `NewErrorFrom`, `NewWrappedError`) on Rays-integrated APIs.
- **Keep CGO-only drivers test-only:** Production library packages must compile with `CGO_ENABLED=0` (`make build-check`). Only import `gorm.io/driver/sqlite` (which depends on `mattn/go-sqlite3`) in `*_test.go` files.
- **IoC boundary on GORM models:** GORM models are instantiated by GORM, not the Rays container; never place `@:"Inject"` fields on model structs.

### Testing Requirements

- **Exact 100% statement coverage is mandatory** in both the root module and `pkg/contrib/otel`. `scripts/check-coverage.awk` fails `make test` if even a single statement is uncovered (no rounding to `100.0%`).
- **Test style:**
  - Use **Ginkgo v2** + **Gomega** in external `*_test` packages (`core_test`, `tx_test`, `util_test`, `autoconfig_test`, `otel_test`), paired with `github.com/BeamFoundry/rays/pkg/testing` (`AddBeamFor`, `GetContainer`, `GetBeamScopedInstance`, `GetLogger`) and in-memory SQLite.
  - Use standard Go `testing` in internal `*_internal_test.go` files (e.g., `pkg/core/query_internal_test.go`) when white-box testing of unexported helpers or error branches is needed to maintain 100% coverage.
- **Global state hygiene:** `rays.ApplicationContext()` and `gormlogger.Default` are process-global. Always restore logger output, custom variables, and container state using `DeferCleanup(...)` and `GetContainer().Shutdown()` where appropriate.

## Branching, Commits & Releases

- **Conventional Commits** (`feat:`, `fix:`, `chore:`, `feat!:`, etc.) drive automated versioning via `release-please` (`.github/workflows/release.yml`).
- **Dual-branch model:**
  - `next`: active development and prereleases (`vX.Y.Z-rc.N`, tracked in `.release-please-next-manifest.json`, `skip-changelog: true`).
  - `main`: stable releases (`vX.Y.Z`, tracked in `.release-please-manifest.json`) and automatic Hugo docs deployment to GitHub Pages (`.github/workflows/hugo.yml`).
- **Cross-branch sync:** Maintenance commits and dependency updates landed on `main` should be cherry-picked to `next` using `git cherry-pick -x` so `scripts/release-preflight.sh` recognizes them during `make prerelease`.
- **Two released packages:** Root module tags are `vX.Y.Z`; OpenTelemetry submodule tags are `pkg/contrib/otel/vX.Y.Z`.
- **Documentation:** Update `docs/content/docs/` (and `README.md` where applicable) when changing user-facing APIs or configuration. Do not commit generated `docs/public/` output (gitignored).
