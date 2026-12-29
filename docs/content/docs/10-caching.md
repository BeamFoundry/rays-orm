---
title: "10. Repository Caching"
weight: 10
---

# Repository Caching

Rays ORM integrates directly with **`github.com/BeamFoundry/rays-cache`** (`pkg/repo`) to provide opt-in,
entity- and query-level caching for any repository embedding `OrmRepository[T, K]`.

Repositories that do **not** embed `Cacheable` incur zero caching overhead.

---

## 1. Enabling Caching

### Register `rays-cache` Auto-Configuration

Blank-import `github.com/BeamFoundry/rays-cache` in your `main.go` alongside `rays-orm` so the Rays container
registers the default `CacheManager` Beam:

```go
package main

import (
    "os"

    "github.com/BeamFoundry/rays"

    _ "github.com/BeamFoundry/rays-cache"
    _ "github.com/BeamFoundry/rays-orm"
)

func main() {
    ctx := rays.ApplicationContext()
    if err := ctx.Initialize(); err != nil {
        err.LogErrorWithStackTrace()
        os.Exit(1)
    }
    ctx.Run()
}
```

### Opt In with `Cacheable`

Embed `cachecore.Cacheable` (`github.com/BeamFoundry/rays-cache/pkg/core`) in your repository struct and optionally
annotate derived query and eviction `func` fields with `@:"Cache{...}"`, `@:"CacheSkip"`, or `@:"CacheEvict{...}"`:

```go
package repositories

import (
    cachecore "github.com/BeamFoundry/rays-cache/pkg/core"
    . "github.com/BeamFoundry/rays-orm/pkg/core"
    . "github.com/BeamFoundry/rays/pkg/lang"
)

type User struct {
    ID    uint
    Email string
    Role  string
}

type UserRepository struct {
    OrmRepository[User, uint]
    cachecore.Cacheable `Name:"users" TTL:"5m" TxAware:"true" CloneMode:"AUTO"`

    findByEmail  func(string) Optional[*User]        `@:"Cache{TTL=2m,CacheNil=true}"`
    findByRole   func(string, ...OrmQueryFunc) []User `@:"Cache{Region=users.roles,TTL=30s}"`
    findLiveByID func(uint) *User                    `@:"CacheSkip"`
    evictByEmail func(string) Error                  `@:"CacheEvict{Key=findByEmail}"`
    resetAll     func() Error                        `@:"CacheEvict{All=true}"`
}

func (this *UserRepository) FindByEmail(email string) Optional[*User] {
    return this.findByEmail(email)
}

func (this *UserRepository) EvictByEmail(email string) Error {
    return this.evictByEmail(email)
}

func (this *UserRepository) ResetCache() Error {
    return this.resetAll()
}
```

`Cacheable` and field directives support all Rays declarative annotation forms, including `${path:default}` YAML
placeholders and direct config object binding (see the `rays-cache` documentation for full YAML configuration).

### Common `Cacheable` Tags

| Tag | Default | Description |
| :--- | :--- | :--- |
| `Name` | Lowercase entity/repo name | Entity cache region name (also reads `rays.cache.caches.<Name>` from YAML). |
| `QueryRegion` | `<Name>.queries` | Default region for cached derived query methods. |
| `L2` | *(from YAML)* | Optional L2 provider override (e.g. `"redis:primary"`). |
| `TTL` / `TTI` | *(from YAML)* | Default expiration / sliding idle timeout. |
| `L1Only` | `false` | Force L1-only caching even when an L2 provider is configured. |
| `TxAware` | `true` | Bypass cache reads inside active transactions and defer writes/evictions until post-commit. |
| `CacheNil` | `false` | Enable negative caching for missing entities (`gorm.ErrRecordNotFound`). |
| `CloneMode` | `AUTO` | L1 value isolation mode (`NONE`, `AUTO`, `DEEP_COPY`, `CODEC`). |
| `SaveMode` | `AUTO` | Entity cache write strategy on `Save`/`SaveAll` (`AUTO`, `UPDATE`, `INVALIDATE`). |

---

## 2. CRUD & Entity Caching Semantics

When `Cacheable` is enabled, `OrmRepository[T, K]` automatically coordinates caching across base CRUD methods:

* **`FindById(id)`**: Uses singleflight `GetOrLoad` against the entity cache. Genuine `gorm.ErrRecordNotFound` misses
  can be negative-cached when `CacheNil:"true"`, while database/connection errors are **never** negative-cached and do
  not double-query the database. If the cache backend itself errors (e.g. closed cache or `FAIL_CLOSED` L2 failure),
  `FindById` falls back to the database.
* **`Save(object)` & `SaveAll(objects)`**: Extracts entity primary keys automatically from GORM's schema after the
  database write succeeds, updates or invalidates the entity cache according to `SaveMode`, and clears all linked query
  caches. Entities whose primary key cannot be extracted (for example, composite primary keys or mismatched `ID` types)
  fall back to invalidating the entity cache (while preserving post-commit timing inside transactions). For
  high-concurrency non-transactional updates to the same entity, set `SaveMode:"INVALIDATE"` on `Cacheable` so
  out-of-order writers cannot overwrite a newer cached snapshot with an older one.
* **`Delete(object)` & `DeleteById(id)`**: Evicts the deleted entity from the entity cache and clears all linked query
  caches.

---

## 3. Derived Queries, Eviction Triggers & Bypass Rules

* **Cached derived queries:** `find*`, `query*`, and `list*` fields returning `*T`, `[]T`, or `Optional[*T]` (with or
  without a trailing `Error`) are automatically wrapped by `RepositoryCache.WrapQueryFunc`. Database failures are never
  cached as empty or negative results even when the field omits an `Error` return value and `CacheNil=true` is enabled.
* **Standalone `@:"CacheEvict"` triggers:** `func` fields annotated with `@:"CacheEvict{...}"` (or
  `@:"Cache{Evict=true}"` / `@:"Cache{EvictAll=true}"`) that are not derived query names (such as `evictByEmail func(string) Error`
  or `resetAll func()`) are bound as pure cache eviction triggers. Standalone eviction fields must return either nothing
  or a single nilable error (`Error` / `error`); otherwise `PostConstruct` fails fast.
* **Automatic cache bypass:**
  * `@:"CacheSkip"` (or `@:"Cache{Skip=true}"`) always executes directly against the database.
  * Lazy `Stream[T]` return types automatically bypass caching.
  * `*gorm.DB` query builder return types are **never** cached.
  * Methods declaring `...OrmQueryFunc` cache calls with no dynamic scopes, and automatically bypass caching whenever
    one or more `OrmQueryFunc` arguments are passed.

---

## 4. Transaction Awareness

With `TxAware:"true"` (the default) and an active Rays `TransactionManager` transaction on the current goroutine:

1. **Reads bypass the cache** (`FindById` and derived queries without `BypassTx` hit the database directly) so
   transactional isolation and read-your-own-writes are preserved. A derived query field annotated with
   `@:"Cache{BypassTx=true}"` explicitly opts out of transaction-aware reads and may serve committed cached entries
   during an active transaction.
2. **Writes and evictions defer to `TransactionManager.AfterCommit`**: `Save`, `SaveAll`, `Delete`, `DeleteById`, and
   `@:"CacheEvict"` (unless `BypassTx=true` is set on the eviction directive) capture snapshots/IDs and execute in FIFO
   order during `TransactionManager.End()` strictly after the database transaction commits.
3. **Rollbacks and partial multi-database commits:** On an ordinary rollback, all queued `AfterCommit` cache updates are
   discarded and cached entries remain untouched. In a best-effort multi-database transaction, if one `GormTransactionalManager`
   database commits and a subsequent database fails to commit, `rays` discards `AfterCommit` and runs `AfterRollback` —
   for base repository write methods (`Save`, `SaveAll`, `Delete`, `DeleteById`), `OrmRepository` tracks per-driver
   commit outcomes and automatically invalidates (`InvalidateAll`) the repository cache for any database that already
   committed while leaving rolled-back databases untouched. Raw `repo.Query(...)` writes and custom `GormTransactional`
   implementations that do not track per-driver commit outcomes are not automatically tracked and require
   application-level cache invalidation during partial-commit recovery.

---

## 5. Manual Invalidation (`repo.Cache()`)

Direct GORM queries executed via `repo.Query(...)` (such as bulk `.Updates(...)` or `.Delete(...)`) bypass `Save` and
`Delete`. Use `repo.Cache()` to access the underlying `*repo.RepositoryCache[T, K]` for manual invalidation.

> **Important:** `InvalidateAll` and `InvalidateQueries` execute **immediately** — they do not check whether a Rays
> transaction is active. Calling them inside an active transaction clears the cache before commit, allowing concurrent
> readers to reload and cache the pre-commit row until TTL expires.

Outside a transaction (or after `txManager.Transactional(...)` returns):

```go
if err := userRepo.Query().Where("status = ?", "EXPIRED").Delete(&User{}).Error; err != nil {
    return NewErrorFrom(err)
}
if rc := userRepo.Cache(); rc != nil {
    if err := rc.InvalidateAll(ctx); err != nil {
        return err
    }
}
```

Inside an active transaction, register invalidation via `txManager.AfterCommit(...)` — and in multi-database
transactions, also via `txManager.AfterRollback(...)` so a partial commit still invalidates the cache (on an ordinary
rollback the extra invalidation simply triggers a reload on the next read):

```go
return txManager.Transactional(func() Error {
    if err := userRepo.Query().Where("status = ?", "EXPIRED").Delete(&User{}).Error; err != nil {
        return NewErrorFrom(err)
    }
    if rc := userRepo.Cache(); rc != nil {
        postCtx := context.WithoutCancel(txManager.GetContext())
        invalidate := func() Error {
            return rc.InvalidateAll(postCtx)
        }
        if err := txManager.AfterCommit(invalidate); err != nil {
            return err
        }
        return txManager.AfterRollback(invalidate)
    }
    return nil
})
```

---

## 6. Startup Validation & Multi-Tenancy Notes

* **Fail-fast validation:** Malformed `Cacheable` / `@:"Cache..."` tags, invalid standalone `@:"CacheEvict"` return
  signatures, unknown L2 providers, and incompatible L1-only region targets fail container initialization during
  `PostConstruct`.
* **Missing `CacheManager`:** If a repository embeds `Cacheable` without a registered `CacheManager` Beam (for example,
  in unit tests that do not import `_ "github.com/BeamFoundry/rays-cache"`), `OrmRepository` logs a warning and runs
  uncached (standalone `@:"CacheEvict"` fields still bind to safe no-ops so calls never panic).
* **Multi-tenancy & multi-database routing:**
  * **Context splitting (`GormTransactionalResolver`):** Combining `Cacheable` with `GormTransactionalResolver` is
    rejected at startup in `PostConstruct` because a single `RepositoryCache` keys entries by entity ID and query
    arguments rather than runtime context values, which would otherwise risk cross-tenant cache leaks.
  * **Type splitting:** Because `rays-cache` derives default cache names from the entity type `T` (e.g. `"user"` and
    `"user.queries"`), two `Cacheable` repositories for the **same** entity type `T` routed to **different** databases
    must specify distinct `Cacheable` `Name:"..."` (and `QueryRegion:"..."` / field `Region` when overridden) tags.
    `PostConstruct` validates cache region ownership per database driver at startup and fails fast on accidental
    cross-database region collisions.
