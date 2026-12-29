package core

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"

	"github.com/timandy/routine"
	"gorm.io/gorm"

	cachecore "github.com/BeamFoundry/rays-cache/pkg/core"
	"github.com/BeamFoundry/rays-cache/pkg/repo"
	. "github.com/BeamFoundry/rays/pkg/core"
	. "github.com/BeamFoundry/rays/pkg/lang"
)

// GormTransactional represent the interface of a Transactional [gorm.DB]
type GormTransactional interface {
	Transactional[gorm.DB]
}

// GormTransactionalResolver can be implemented by a repository struct embedding [OrmRepository]
// to return a [GormTransactional] for a given [context.Context] (for example, using an injected
// [Foundry] of [GormTransactional]).
type GormTransactionalResolver interface {
	GormTransactional(ctx context.Context) GormTransactional
}

// OrmEntityTypeProvider is implemented by [OrmRepository] (and promoted to any embedding repository)
// to expose the managed entity's [reflect.Type].
type OrmEntityTypeProvider interface {
	EntityType() reflect.Type
}

// OrmRepositoryTypeFromContext extracts the embedding repository's [reflect.Type] (e.g. *UserRepository)
// from a Prototype [context.Context] (checking [PrototypeContextProxyType] first, then [PrototypeContextParentType]).
func OrmRepositoryTypeFromContext(ctx context.Context) reflect.Type {
	if t, ok := ctx.Value(PrototypeContextProxyType).(reflect.Type); ok {
		return t
	}
	if t, ok := ctx.Value(PrototypeContextParentType).(reflect.Type); ok {
		return t
	}
	return nil
}

// OrmEntityTypeFromContext extracts the entity's [reflect.Type] (e.g. User) from a Prototype [context.Context]
// (checking [PrototypeContextProxyInstance] first, then [PrototypeContextParentInstance]).
func OrmEntityTypeFromContext(ctx context.Context) reflect.Type {
	if p, ok := ctx.Value(PrototypeContextProxyInstance).(OrmEntityTypeProvider); ok {
		return p.EntityType()
	}
	if p, ok := ctx.Value(PrototypeContextParentInstance).(OrmEntityTypeProvider); ok {
		return p.EntityType()
	}
	return nil
}

type OrmRepositoryInterface[T any, K comparable] interface {
	// Query() lets you execute queries on <T>, calling gorm Model() *gorm.DB first.
	Query(queries ...OrmQueryFunc) *gorm.DB
	// FindById() lets you find an optional model pointer by its Id or type <ID>.
	FindById(id K) Optional[*T]
	// Delete() lets you delete a model <T> pointer, previously returned.
	Delete(object *T) Error
	// DeleteById() lets you delete a model using its id of type <ID>.
	DeleteById(id K) Error
	// Save() saves a model <T> pointer, returning the pointer and/or an Error.
	Save(object *T) (*T, Error)
	// SaveAll saves a slice of <T> pointers, returning it and/or an Error.
	SaveAll(object []*T) ([]*T, Error)
}

type txContextEntry struct {
	//nolint:containedctx // Caches resolved GormTransactional for the active goroutine context
	ctx context.Context
	tx  GormTransactional
}

type OrmRepository[T any, K comparable] struct {
	Repository
	txManager          TransactionManager `@:"Inject"`
	transactionManager GormTransactional  `@:"Inject"`
	logger             Logging            `@:"Inject"`
	resolver           GormTransactionalResolver
	txCache            routine.ThreadLocal[*txContextEntry]
	cacheManagers      map[string]cachecore.CacheManager `@:"Inject"`
	repoCache          *repo.RepositoryCache[T, K]
	idExtractor        repo.IDExtractor[T, K]
	txProvider         *repo.CacheTransactionProvider
}

// Cache returns the repository's [repo.RepositoryCache] when caching is enabled, or nil otherwise.
func (this *OrmRepository[T, ID]) Cache() *repo.RepositoryCache[T, ID] {
	return this.repoCache
}

func (this *OrmRepository[T, ID]) resolveCacheManager() cachecore.CacheManager {
	for _, k := range slices.Sorted(maps.Keys(this.cacheManagers)) {
		if cm := this.cacheManagers[k]; cm != nil {
			return cm
		}
	}
	return nil
}

// EntityType returns the [reflect.Type] of the entity <T> managed by this repository.
func (this *OrmRepository[T, ID]) EntityType() reflect.Type {
	return reflect.TypeFor[T]()
}

func (this *OrmRepository[T, ID]) tx() GormTransactional {
	if this.resolver == nil {
		return this.transactionManager
	}
	ctx := this.txManager.GetContext()
	comparableCtx := reflect.TypeOf(ctx).Comparable()
	if this.txCache != nil && comparableCtx {
		if entry := this.txCache.Get(); entry != nil && entry.tx != nil && entry.ctx == ctx {
			return entry.tx
		}
	}
	resolved := this.resolver.GormTransactional(ctx)
	if resolved == nil {
		return this.transactionManager
	}
	if this.txCache != nil && comparableCtx {
		this.txCache.Set(&txContextEntry{ctx: ctx, tx: resolved})
	}
	return resolved
}

func (this *OrmRepository[T, ID]) Query(queries ...OrmQueryFunc) *gorm.DB {
	var t T
	db := this.tx().Get().Model(&t)
	if len(queries) > 0 {
		db = db.Scopes(queries...)
	}
	return db
}

func (this *OrmRepository[T, ID]) currentContext() context.Context {
	if this.txManager != nil {
		if ctx := this.txManager.GetContext(); ctx != nil {
			return ctx
		}
	}
	return context.Background()
}

func (this *OrmRepository[T, ID]) findByIdDB(db *gorm.DB, tx GormTransactional, id ID) (Optional[*T], Error) {
	var t T
	if err := db.First(&t, id).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			e := NewErrorFrom(err)
			tx.SetError(e)
			return OptionalEmpty[*T](), e
		}
		return OptionalEmpty[*T](), nil
	}
	return OptionalOf(&t), nil
}

func (this *OrmRepository[T, ID]) findByIdDirect(tx GormTransactional, id ID) Optional[*T] {
	val, err := this.findByIdDB(tx.Get(), tx, id)
	if err != nil {
		return OptionalEmpty[*T]()
	}
	return val
}

func (this *OrmRepository[T, ID]) FindById(id ID) Optional[*T] {
	tx := this.tx()
	if this.repoCache == nil || this.txProvider.ShouldBypassRead(this.repoCache.Metadata().TxAware) {
		return this.findByIdDirect(tx, id)
	}
	val, err := this.repoCache.EntityCache().GetOrLoad(this.currentContext(), id, func(loadCtx context.Context) (Optional[*T], Error) {
		db := withMergedLoadContext(loadCtx, tx.Get())
		res, dbErr := this.findByIdDB(db, tx, id)
		if dbErr != nil {
			return OptionalEmpty[*T](), &dbLoadError{baseError: dbErr}
		}
		return res, nil
	})
	if err != nil {
		if _, ok := errors.AsType[*dbLoadError](err); ok {
			return OptionalEmpty[*T]()
		}
		return this.findByIdDirect(tx, id)
	}
	return val
}

func (this *OrmRepository[T, ID]) hasUnextractableID(objects ...*T) bool {
	for _, obj := range objects {
		if obj == nil {
			continue
		}
		if this.idExtractor == nil {
			return true
		}
		if _, ok := this.idExtractor(obj); !ok {
			return true
		}
	}
	return false
}

func (this *OrmRepository[T, ID]) invalidateEntityCacheIfNeeded(ctx context.Context, objects ...*T) {
	meta := this.repoCache.Metadata()
	if meta.SaveMode == cachecore.SaveModes.INVALIDATE ||
		(meta.SaveMode == cachecore.SaveModes.AUTO && this.txProvider.ShouldBypassRead(meta.TxAware)) {
		return
	}
	if !this.hasUnextractableID(objects...) {
		return
	}
	if cacheErr := this.txProvider.DeferOrRun(ctx, meta.TxAware, func(c context.Context) Error {
		return this.repoCache.EntityCache().Clear(c)
	}); cacheErr != nil {
		this.logger.WarnContext(ctx, "Fallback entity cache invalidation failed", "repo", meta.Name, "error", cacheErr.Error())
	}
}

func (this *OrmRepository[T, ID]) registerPartialCommitInvalidation(ctx context.Context, tx GormTransactional) {
	if !this.txProvider.ShouldBypassRead(this.repoCache.Metadata().TxAware) {
		return
	}
	tracker, ok := tx.(txCommitTracker)
	if !ok {
		return
	}
	committed, newlyMarked := tracker.MarkPartialCommitHook(this)
	if !newlyMarked {
		return
	}
	detachedCtx := context.WithoutCancel(ctx)
	if err := this.txManager.AfterRollback(func() Error {
		if !committed.Load() {
			return nil
		}
		postCtx, cancel := context.WithTimeout(detachedCtx, partialCommitInvalidationTimeout)
		defer cancel()
		if invErr := this.repoCache.InvalidateAll(postCtx); invErr != nil {
			this.logger.WarnContext(postCtx, "Partial-commit cache invalidation failed", "repo", this.repoCache.Metadata().Name, "error", invErr.Error())
		}
		return nil
	}); err != nil {
		this.logger.WarnContext(ctx, "Failed to register partial-commit cache invalidation hook", "repo", this.repoCache.Metadata().Name, "error", err.Error())
	}
}

func (this *OrmRepository[T, ID]) deleteDB(object *T) Error {
	tx := this.tx()
	if err := tx.Get().Delete(object).Error; err != nil {
		e := NewErrorFrom(err)
		tx.SetError(e)
		return e
	}
	return nil
}

func (this *OrmRepository[T, ID]) Delete(object *T) Error {
	if this.repoCache != nil {
		if err := this.repoCache.Delete(object, this.deleteDB); err != nil {
			return err
		}
		this.registerPartialCommitInvalidation(this.currentContext(), this.tx())
		return nil
	}
	return this.deleteDB(object)
}

func (this *OrmRepository[T, ID]) deleteByIdDB(id ID) Error {
	tx := this.tx()
	var t T
	if err := tx.Get().Delete(&t, id).Error; err != nil {
		e := NewErrorFrom(err)
		tx.SetError(e)
		return e
	}
	return nil
}

func (this *OrmRepository[T, ID]) DeleteById(id ID) Error {
	if this.repoCache != nil {
		if err := this.repoCache.DeleteById(id, this.deleteByIdDB); err != nil {
			return err
		}
		this.registerPartialCommitInvalidation(this.currentContext(), this.tx())
		return nil
	}
	return this.deleteByIdDB(id)
}

func (this *OrmRepository[T, ID]) saveDB(object *T) (*T, Error) {
	tx := this.tx()
	if err := tx.Get().Save(object).Error; err != nil {
		e := NewErrorFrom(err)
		tx.SetError(e)
		return nil, e
	}
	return object, nil
}

func (this *OrmRepository[T, ID]) Save(object *T) (*T, Error) {
	if this.repoCache != nil {
		saved, err := this.repoCache.Save(object, this.saveDB)
		if err != nil {
			return nil, err
		}
		ctx := this.currentContext()
		this.invalidateEntityCacheIfNeeded(ctx, saved)
		this.registerPartialCommitInvalidation(ctx, this.tx())
		return saved, nil
	}
	return this.saveDB(object)
}

func (this *OrmRepository[T, ID]) saveAllDB(objects []*T) ([]*T, Error) {
	tx := this.tx()
	if err := tx.Get().Save(objects).Error; err != nil {
		e := NewErrorFrom(err)
		tx.SetError(e)
		return nil, e
	}
	return objects, nil
}

func (this *OrmRepository[T, ID]) SaveAll(objects []*T) ([]*T, Error) {
	if this.repoCache != nil {
		saved, err := this.repoCache.SaveAll(objects, this.saveAllDB)
		if err != nil {
			return nil, err
		}
		ctx := this.currentContext()
		this.invalidateEntityCacheIfNeeded(ctx, saved...)
		this.registerPartialCommitInvalidation(ctx, this.tx())
		return saved, nil
	}
	return this.saveAllDB(objects)
}

func (this *OrmRepository[T, ID]) PostConstruct(parent any) Error {
	this.txCache = routine.NewThreadLocal[*txContextEntry]()
	if resolver, ok := parent.(GormTransactionalResolver); ok {
		this.resolver = resolver
	}
	reflectType := reflect.TypeOf(parent)
	queryBuilder := gormQueryBuilder[T, ID]{}.New(this.logger)

	cacheMeta, cacheErr := repo.ParseRepoMetadata(reflectType, defaultEntityCacheName[T]())
	if cacheErr != nil {
		return cacheErr
	}
	if cacheMeta.Enabled && this.resolver != nil {
		return NewError(
			"IllegalStateError",
			"Cacheable cannot be combined with GormTransactionalResolver",
			"repository", reflectType.String(),
		)
	}

	type pendingField struct {
		function  *reflect.StructField
		gormQuery *gormQuery[T, ID]
		queryFn   func([]reflect.Value) []reflect.Value
		isEvict   bool
		eligible  bool
	}

	var pending []pendingField
	var cachedFields []string
	for field := range reflectType.Elem().Fields() {
		if field.Type.Kind() != reflect.Func {
			continue
		}
		function := &field

		fieldMeta := cacheMeta.Fields[function.Name]
		isEvict := cacheMeta.Enabled && isEvictMode(fieldMeta.Mode)

		var queryFn func([]reflect.Value) []reflect.Value
		gormQuery, err := queryBuilder.Build(function)
		if err != nil {
			if !isEvict {
				err.LogError()
				continue
			}
			standaloneFn, sigErr := buildStandaloneEvictFn(function.Type)
			if sigErr != nil {
				return sigErr
			}
			queryFn = standaloneFn
		} else {
			queryFn = gormQuery.Query(this.tx)
		}

		eligible := cacheMeta.Enabled && isFieldCacheEligible(function.Type, &fieldMeta)
		if eligible {
			cachedFields = append(cachedFields, function.Name)
		}
		pending = append(pending, pendingField{
			function:  function,
			gormQuery: gormQuery,
			queryFn:   queryFn,
			isEvict:   isEvict,
			eligible:  eligible,
		})
	}

	if cacheMeta.Enabled {
		if cm := this.resolveCacheManager(); cm != nil {
			if regErr := registerCacheRegions(cm, resolveDriverIdentity(this.transactionManager), &cacheMeta, cachedFields, reflectType.String()); regErr != nil {
				return regErr
			}
			this.idExtractor = buildIDExtractor[T, ID](queryBuilder.schema)
			rc, err := repo.NewRepositoryCache[T, ID](reflectType, cm, this.txManager, this.idExtractor)
			if err != nil {
				return err
			}
			this.repoCache = rc
			this.txProvider = repo.NewCacheTransactionProvider(this.txManager)
		} else {
			this.logger.Warn("Repository embeds Cacheable but no CacheManager beam is registered; running uncached", "repository", reflectType.String())
		}
	}

	for _, pf := range pending {
		queryFn := pf.queryFn
		if this.repoCache != nil && pf.eligible {
			hasTrailingErr := pf.function.Type.NumOut() > 1 && pf.function.Type.Out(1) == langErrorType
			if pf.gormQuery != nil && !hasTrailingErr {
				syntheticField := *pf.function
				syntheticField.Type = withTrailingErrorType(pf.function.Type)
				wrapped, wrapErr := this.repoCache.WrapQueryFunc(&syntheticField, pf.gormQuery.QueryReportingError(this.tx))
				if wrapErr != nil {
					return wrapErr
				}
				queryFn = func(in []reflect.Value) []reflect.Value {
					return wrapped(in)[:1]
				}
			} else {
				wrapped, wrapErr := this.repoCache.WrapQueryFunc(pf.function, queryFn)
				if wrapErr != nil {
					return wrapErr
				}
				queryFn = wrapped
			}
		}

		f := reflect.ValueOf(parent).Elem().FieldByName(pf.function.Name)
		if !pf.function.IsExported() {
			f = UnprotectValue(f)
		}
		f.Set(reflect.MakeFunc(pf.function.Type, queryFn))
	}
	return nil
}
