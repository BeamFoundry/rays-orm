package core

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cachecore "github.com/BeamFoundry/rays-cache/pkg/core"
	"github.com/BeamFoundry/rays-cache/pkg/repo"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	. "github.com/BeamFoundry/rays/pkg/lang"
)

const partialCommitInvalidationTimeout = 10 * time.Second

var (
	errorInterfaceType = reflect.TypeFor[error]()
	langErrorType      = reflect.TypeFor[Error]()
	gormDBType         = reflect.TypeFor[*gorm.DB]()
)

type baseError = Error

type dbLoadError struct {
	baseError
}

type gormDriverProvider interface {
	Driver() *gorm.DB
}

type txCommitTracker interface {
	MarkPartialCommitHook(key any) (*atomic.Bool, bool)
}

type mergedLoadContext struct {
	context.Context                 //nolint:containedctx // Implements context.Context to merge provider and loader contexts
	primary         context.Context //nolint:containedctx // Preserves custom transaction provider values alongside loader context
	secondary       context.Context //nolint:containedctx // Fallback context for values propagated by the cache loader
}

func (m *mergedLoadContext) Value(key any) any {
	if v := m.primary.Value(key); v != nil {
		return v
	}
	return m.secondary.Value(key)
}

func withMergedLoadContext(loadCtx context.Context, db *gorm.DB) *gorm.DB {
	var providerCtx context.Context
	if db.Statement != nil {
		providerCtx = db.Statement.Context
	}
	if providerCtx == nil || providerCtx == context.Background() {
		return db.WithContext(loadCtx)
	}
	cancelCtx := providerCtx //nolint:contextcheck // Preserves custom transaction provider's deadline/cancellation
	if providerCtx.Done() == nil && loadCtx.Done() != nil {
		cancelCtx = loadCtx
	}
	return db.WithContext(&mergedLoadContext{
		Context:   cancelCtx,
		primary:   providerCtx,
		secondary: loadCtx,
	})
}

type cacheRegionKey struct {
	manager any
	region  string
}

var (
	cacheRegionDriversMu sync.Mutex
	cacheRegionDrivers   = make(map[cacheRegionKey]any)
)

func resolveDriverIdentity(tx GormTransactional) any {
	if dp, ok := tx.(gormDriverProvider); ok {
		return dp.Driver()
	}
	return tx
}

func registerCacheRegions(cm cachecore.CacheManager, driver any, meta *repo.RepoMetadata, cachedFields []string, repoName string) Error {
	regions := collectRepoCacheRegions(meta, cachedFields)
	cacheRegionDriversMu.Lock()
	defer cacheRegionDriversMu.Unlock()

	for _, region := range regions {
		key := cacheRegionKey{manager: cm, region: region}
		if existing, ok := cacheRegionDrivers[key]; ok && existing != driver {
			return NewError(
				"IllegalStateError",
				"Cache region is already bound to a different database driver; specify distinct Cacheable Name/Region tags",
				"region", region,
				"repository", repoName,
			)
		}
	}
	for _, region := range regions {
		cacheRegionDrivers[cacheRegionKey{manager: cm, region: region}] = driver
	}
	return nil
}

func targetRegionName(name, region string) string {
	if name != "" {
		return name
	}
	return region
}

func isStreamReturnType(out0 reflect.Type) bool {
	return strings.Contains(out0.PkgPath(), "pkg/util/stream") || strings.HasPrefix(out0.Name(), "Stream[")
}

func isFieldCacheEligible(ft reflect.Type, fm *repo.FieldCacheMetadata) bool {
	if fm.Mode == repo.FieldCacheSkip {
		return false
	}
	if isEvictMode(fm.Mode) {
		return true
	}
	numOut := ft.NumOut()
	if numOut == 0 || numOut > 2 || (numOut == 2 && ft.Out(1) != langErrorType) {
		return false
	}
	out0 := ft.Out(0)
	return out0 != gormDBType && !out0.Implements(errorInterfaceType) && !isStreamReturnType(out0)
}

func collectRepoCacheRegions(meta *repo.RepoMetadata, cachedFields []string) []string {
	seen := make(map[string]struct{}, 2+len(cachedFields))
	var regions []string
	add := func(name string) {
		if name == "" {
			return
		}
		if _, ok := seen[name]; !ok {
			seen[name] = struct{}{}
			regions = append(regions, name)
		}
	}
	add(meta.Name)
	add(meta.QueryRegion)
	for _, fieldName := range cachedFields {
		fm := meta.Fields[fieldName]
		if len(fm.Evicts) > 0 {
			for _, ev := range fm.Evicts {
				add(targetRegionName(ev.Name, ev.Region))
			}
			continue
		}
		if target := targetRegionName(fm.Name, fm.Region); target != "" {
			add(target)
		} else if fm.L1Only && !meta.L1Only {
			add(meta.QueryRegion + ".l1")
		}
	}
	return regions
}

func defaultEntityCacheName[T any]() string {
	rt := reflect.TypeFor[T]()
	for rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	if rt.Name() == "" {
		return "entity"
	}
	return strings.ToLower(rt.Name())
}

func buildIDExtractor[T any, ID comparable](s *schema.Schema) repo.IDExtractor[T, ID] {
	if s == nil || len(s.PrimaryFields) != 1 {
		return nil
	}
	pkField := s.PrimaryFields[0]
	return func(entity *T) (ID, bool) {
		var zero ID
		if entity == nil {
			return zero, false
		}
		val, isZero := pkField.ValueOf(context.Background(), reflect.ValueOf(entity))
		if isZero {
			return zero, false
		}
		if id, ok := val.(ID); ok {
			return id, true
		}
		rv := reflect.ValueOf(val)
		if rv.Kind() == reflect.Pointer {
			rv = rv.Elem()
		}
		if id, ok := rv.Interface().(ID); ok {
			return id, true
		}
		return zero, false
	}
}

func isEvictMode(mode repo.FieldCacheMode) bool {
	return mode == repo.FieldCacheEvict || mode == repo.FieldCacheEvictAll
}

func isNilableKind(k reflect.Kind) bool {
	switch k {
	case reflect.Interface, reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return true
	default:
		return false
	}
}

func buildStandaloneEvictFn(ft reflect.Type) (func([]reflect.Value) []reflect.Value, Error) {
	numOut := ft.NumOut()
	if numOut > 1 || (numOut == 1 && (!ft.Out(0).Implements(errorInterfaceType) || !isNilableKind(ft.Out(0).Kind()))) {
		return nil, NewError(
			illegalArgumentError,
			"Standalone CacheEvict function must return nothing or a nilable error",
			"signature", ft.String(),
		)
	}
	return func([]reflect.Value) []reflect.Value {
		if numOut == 0 {
			return nil
		}
		return []reflect.Value{reflect.Zero(ft.Out(0))}
	}, nil
}

func withTrailingErrorType(ft reflect.Type) reflect.Type {
	in := make([]reflect.Type, ft.NumIn())
	for i := range ft.NumIn() {
		in[i] = ft.In(i)
	}
	out := make([]reflect.Type, ft.NumOut()+1)
	for i := range ft.NumOut() {
		out[i] = ft.Out(i)
	}
	out[ft.NumOut()] = langErrorType
	return reflect.FuncOf(in, out, ft.IsVariadic())
}
