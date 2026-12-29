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

func (this *OrmRepository[T, ID]) findByIdDB(ctx context.Context, tx GormTransactional, id ID) (Optional[*T], Error) {
	var t T
	if err := tx.Get().WithContext(ctx).First(&t, id).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			e := NewErrorFrom(err)
			tx.SetError(e)
			return OptionalEmpty[*T](), e
		}
		return OptionalEmpty[*T](), nil
	}
	return OptionalOf(&t), nil
}

func (this *OrmRepository[T, ID]) findByIdDirect(ctx context.Context, tx GormTransactional, id ID) Optional[*T] {
	val, err := this.findByIdDB(ctx, tx, id)
	if err != nil {
		return OptionalEmpty[*T]()
	}
	return val
}

func (this *OrmRepository[T, ID]) FindById(id ID) Optional[*T] {
	tx := this.tx()
	ctx := this.currentContext()
	if this.repoCache == nil || (this.repoCache.Metadata().TxAware && this.txManager != nil && this.txManager.IsActive()) {
		return this.findByIdDirect(ctx, tx, id)
	}
	val, err := this.repoCache.EntityCache().GetOrLoad(ctx, id, func(loadCtx context.Context) (Optional[*T], Error) {
		res, dbErr := this.findByIdDB(loadCtx, tx, id)
		if dbErr != nil {
			return OptionalEmpty[*T](), &dbLoadError{baseError: dbErr}
		}
		return res, nil
	})
	if err != nil {
		if _, ok := errors.AsType[*dbLoadError](err); ok {
			return OptionalEmpty[*T]()
		}
		return this.findByIdDirect(ctx, tx, id)
	}
	return val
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
		return this.repoCache.Delete(object, this.deleteDB)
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
		return this.repoCache.DeleteById(id, this.deleteByIdDB)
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
		return this.repoCache.Save(object, this.saveDB)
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
		return this.repoCache.SaveAll(objects, this.saveAllDB)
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

	cacheMeta, cacheErr := repo.ParseRepoMetadata(reflectType, "")
	if cacheErr != nil {
		return cacheErr
	}
	if cacheMeta.Enabled {
		if this.resolver != nil {
			return NewError(
				"IllegalStateError",
				"Cacheable cannot be combined with GormTransactionalResolver",
				"repository", reflectType.String(),
			)
		}
		if cm := this.resolveCacheManager(); cm != nil {
			rc, err := repo.NewRepositoryCache[T, ID](reflectType, cm, this.txManager, buildIDExtractor[T, ID](queryBuilder.schema))
			if err != nil {
				return err
			}
			this.repoCache = rc
		} else {
			this.logger.Warn("Repository embeds Cacheable but no CacheManager beam is registered; running uncached", "repository", reflectType.String())
		}
	}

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

		if this.repoCache != nil && (isEvict || function.Type.Out(0) != gormDBType) {
			wrapped, wrapErr := this.repoCache.WrapQueryFunc(function, queryFn)
			if wrapErr != nil {
				return wrapErr
			}
			queryFn = wrapped
		}

		f := reflect.ValueOf(parent).Elem().FieldByName(function.Name)
		if !function.IsExported() {
			f = UnprotectValue(f)
		}
		f.Set(reflect.MakeFunc(function.Type, queryFn))
	}
	return nil
}
