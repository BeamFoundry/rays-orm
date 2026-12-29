package core

import (
	"context"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BeamFoundry/rays"
	"github.com/BeamFoundry/rays-cache/pkg/cache"
	cachecore "github.com/BeamFoundry/rays-cache/pkg/core"
	"github.com/BeamFoundry/rays-cache/pkg/repo"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	. "github.com/BeamFoundry/rays/pkg/core"
	. "github.com/BeamFoundry/rays/pkg/lang"
)

type structValueError struct{}

func (structValueError) Error() string { return "struct error" }

type stubNonTrackerTx struct{}

type failingAfterRollbackTxMgr struct {
	TransactionManager
}

func (*failingAfterRollbackTxMgr) IsActive() bool              { return true }
func (*failingAfterRollbackTxMgr) GetContext() context.Context { return context.Background() }
func (*failingAfterRollbackTxMgr) AfterRollback(func() Error) Error {
	return NewError("HookError", "after rollback failed")
}

type stubTrackerTx struct {
	stubNonTrackerTx
	flag atomic.Bool
}

func (s *stubTrackerTx) MarkPartialCommitHook(_ any) (*atomic.Bool, bool) {
	return &s.flag, true
}

func TestRegisterPartialCommitHookErrorLog(t *testing.T) {
	type item struct{ ID uint }
	type cachedItemRepo struct {
		OrmRepository[item, uint]
		cachecore.Cacheable `Name:"internal_hook_err"`
	}
	cm := cache.NewCacheManager(nil, nil, nil, OptionalEmpty[cachecore.InvalidationBus](), nil, nil)
	defer func() {
		if closeErr := cm.Close(); closeErr != nil {
			t.Errorf("failed to close cache manager: %v", closeErr)
		}
	}()

	txMgr := &failingAfterRollbackTxMgr{}
	rc, err := repo.NewRepositoryCache[item, uint](reflect.TypeFor[*cachedItemRepo](), cm, txMgr, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	r := &OrmRepository[item, uint]{
		txManager:  txMgr,
		logger:     rays.ApplicationContext().LoggerForPackage("github.com/BeamFoundry/rays-orm/pkg/core"),
		repoCache:  rc,
		txProvider: repo.NewCacheTransactionProvider(txMgr),
	}
	r.registerPartialCommitInvalidation(context.Background(), &stubTrackerTx{})
}

func (*stubNonTrackerTx) Start() Error     { return nil }
func (*stubNonTrackerTx) Commit() Error    { return nil }
func (*stubNonTrackerTx) Rollback() Error  { return nil }
func (*stubNonTrackerTx) End()             {}
func (*stubNonTrackerTx) SetError(_ Error) {}
func (*stubNonTrackerTx) Error() Error     { return nil }
func (*stubNonTrackerTx) Get() *gorm.DB    { return &gorm.DB{} }

func TestBuildIDExtractor(t *testing.T) {
	t.Run("nil schema returns nil", func(t *testing.T) {
		if ext := buildIDExtractor[struct{ ID uint }, uint](nil); ext != nil {
			t.Fatal("expected nil extractor for nil schema")
		}
	})

	t.Run("composite primary key returns nil", func(t *testing.T) {
		type compositeModel struct {
			TenantID uint `gorm:"primaryKey"`
			ItemID   uint `gorm:"primaryKey"`
		}
		qb := gormQueryBuilder[compositeModel, uint]{}.New(nil)
		if ext := buildIDExtractor[compositeModel, uint](qb.schema); ext != nil {
			t.Fatal("expected nil extractor for composite primary key")
		}
	})

	t.Run("extracts scalar, pointer, zero, nil, and mismatched PKs", func(t *testing.T) {
		type scalarModel struct {
			ID uint `gorm:"primaryKey"`
		}
		qbScalar := gormQueryBuilder[scalarModel, uint]{}.New(nil)
		extScalar := buildIDExtractor[scalarModel, uint](qbScalar.schema)
		if extScalar == nil {
			t.Fatal("expected non-nil extractor")
		}
		if _, ok := extScalar(nil); ok {
			t.Fatal("expected false for nil entity")
		}
		if _, ok := extScalar(&scalarModel{ID: 0}); ok {
			t.Fatal("expected false for zero PK")
		}
		if id, ok := extScalar(&scalarModel{ID: 42}); !ok || id != 42 {
			t.Fatalf("expected (42, true), got (%d, %v)", id, ok)
		}

		// Mismatched K type (string vs uint PK) returns false.
		extMismatch := buildIDExtractor[scalarModel, string](qbScalar.schema)
		if _, ok := extMismatch(&scalarModel{ID: 7}); ok {
			t.Fatal("expected false for mismatched PK type")
		}

		// Pointer PK field unwrapped to value K.
		type ptrPKModel struct {
			ID *uint `gorm:"primaryKey"`
		}
		qbPtr := gormQueryBuilder[ptrPKModel, uint]{}.New(nil)
		extPtr := buildIDExtractor[ptrPKModel, uint](qbPtr.schema)
		if extPtr == nil {
			t.Fatal("expected non-nil extractor for pointer PK")
		}
		if _, ok := extPtr(&ptrPKModel{ID: nil}); ok {
			t.Fatal("expected false for nil pointer PK")
		}
		v := uint(99)
		if id, ok := extPtr(&ptrPKModel{ID: &v}); !ok || id != 99 {
			t.Fatalf("expected (99, true), got (%d, %v)", id, ok)
		}
	})
}

func TestBuildStandaloneEvictFn(t *testing.T) {
	fnVoid, err := buildStandaloneEvictFn(reflect.TypeFor[func(string)]())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if outs := fnVoid(nil); outs != nil {
		t.Fatalf("expected nil outs for void func, got %v", outs)
	}

	fnErr, err := buildStandaloneEvictFn(reflect.TypeFor[func(string) error]())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	outs := fnErr(nil)
	if len(outs) != 1 || !outs[0].IsNil() {
		t.Fatalf("expected single nil error return, got %v", outs)
	}

	if _, err := buildStandaloneEvictFn(reflect.TypeFor[func() int]()); err == nil {
		t.Fatal("expected error for non-error return type")
	}
	if _, err := buildStandaloneEvictFn(reflect.TypeFor[func() (int, error)]()); err == nil {
		t.Fatal("expected error for multi-return signature")
	}
	if _, err := buildStandaloneEvictFn(reflect.TypeFor[func() structValueError]()); err == nil {
		t.Fatal("expected error for non-nilable struct error return type")
	}
}

func TestCacheHelpers(t *testing.T) {
	type namedEntity struct{ ID uint }

	var r OrmRepository[namedEntity, uint]
	if ctx := r.currentContext(); ctx == nil {
		t.Fatal("expected non-nil background context when txManager is nil")
	}
	if r.hasUnextractableID(nil) {
		t.Fatal("expected false for nil entity slice element")
	}
	if !r.hasUnextractableID(&namedEntity{ID: 1}) {
		t.Fatal("expected true when idExtractor is nil")
	}

	if got := defaultEntityCacheName[namedEntity](); got != "namedentity" {
		t.Fatalf("expected namedentity, got %q", got)
	}
	if got := defaultEntityCacheName[*namedEntity](); got != "namedentity" {
		t.Fatalf("expected namedentity for pointer type, got %q", got)
	}
	if got := defaultEntityCacheName[struct{ ID uint }](); got != "entity" {
		t.Fatalf("expected entity for anonymous struct, got %q", got)
	}

	// Ensure no-PK schema returns nil extractor too.
	noPK := &schema.Schema{}
	if ext := buildIDExtractor[struct{ Name string }, uint](noPK); ext != nil {
		t.Fatal("expected nil extractor for schema without primary keys")
	}

	// Non-gormDriverProvider falls back to tx identity.
	stub := &stubNonTrackerTx{}
	if resolveDriverIdentity(stub) != stub {
		t.Fatal("expected custom GormTransactional to serve as its own driver identity")
	}

	// collectRepoCacheRegions reserves only effective target regions (Name over Region),
	// implicit .l1 regions, and eviction targets for cache-eligible fields.
	meta := &repo.RepoMetadata{
		Name:        "users",
		QueryRegion: "users.queries",
		Fields: map[string]repo.FieldCacheMetadata{
			"skip":       {Mode: repo.FieldCacheSkip, Region: "ignored.skip"},
			"nameWins":   {Mode: repo.FieldCacheEnabled, Name: "users.custom", Region: "ignored.region"},
			"regionOnly": {Mode: repo.FieldCacheEnabled, Region: "users.list"},
			"l1Only":     {Mode: repo.FieldCacheEnabled, L1Only: true},
			"evict": {Mode: repo.FieldCacheEvict, Evicts: []repo.FieldEvictMetadata{
				{Name: "users.ev1", Region: "ignored.ev"},
				{Region: "users.ev2"},
				{},
			}},
		},
	}
	regions := collectRepoCacheRegions(meta, []string{"nameWins", "regionOnly", "l1Only", "evict"})
	slices.Sort(regions)
	expected := []string{
		"users",
		"users.custom",
		"users.ev1",
		"users.ev2",
		"users.list",
		"users.queries",
		"users.queries.l1",
	}
	if !slices.Equal(regions, expected) {
		t.Fatalf("expected regions %v, got %v", expected, regions)
	}

	// isFieldCacheEligible rejects non-cacheable signatures (0 outs, >2 outs, non-lang.Error 2nd out, error-implementing out0).
	defaultMeta := &repo.FieldCacheMetadata{Mode: repo.FieldCacheDefault}
	if isFieldCacheEligible(reflect.TypeFor[func()](), defaultMeta) {
		t.Fatal("expected 0-return func to be ineligible")
	}
	if isFieldCacheEligible(reflect.TypeFor[func() (int, Error, int)](), defaultMeta) {
		t.Fatal("expected 3-return func to be ineligible")
	}
	if isFieldCacheEligible(reflect.TypeFor[func() (*namedEntity, error)](), defaultMeta) {
		t.Fatal("expected (*T, error) func with non-lang.Error to be ineligible")
	}
	if isFieldCacheEligible(reflect.TypeFor[func() structValueError](), defaultMeta) {
		t.Fatal("expected error-implementing first return to be ineligible")
	}
	if !isFieldCacheEligible(reflect.TypeFor[func() (*namedEntity, Error)](), defaultMeta) {
		t.Fatal("expected (*T, lang.Error) func to be eligible")
	}

	// withMergedLoadContext preserves provider values/deadlines and falls back to loadCtx values/cancellation.
	baseDB, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("failed to open sqlite db: %v", err)
	}
	type keyA struct{}
	type keyB struct{}
	loadCtx := context.WithValue(context.Background(), keyB{}, "from-load")

	// Background provider context falls back directly to loadCtx.
	mergedBG := withMergedLoadContext(loadCtx, baseDB.WithContext(context.Background()))
	if mergedBG.Statement.Context.Value(keyB{}) != "from-load" {
		t.Fatal("expected loadCtx value when provider context is Background")
	}

	// Provider context with values and no Done merges with cancellable loadCtx.
	provCtx := context.WithValue(context.Background(), keyA{}, "from-provider")
	cancelLoadCtx, cancel := context.WithTimeout(loadCtx, time.Minute)
	defer cancel()
	merged := withMergedLoadContext(cancelLoadCtx, baseDB.WithContext(provCtx))
	if merged.Statement.Context.Value(keyA{}) != "from-provider" {
		t.Fatal("expected provider context value to be preserved")
	}
	if merged.Statement.Context.Value(keyB{}) != "from-load" {
		t.Fatal("expected loadCtx fallback value to be preserved")
	}
	if _, hasDeadline := merged.Statement.Context.Deadline(); !hasDeadline {
		t.Fatal("expected deadline from cancellable loadCtx when provider context has no Done")
	}

	// Provider context with its own deadline retains provider deadline.
	provDeadlineCtx, provCancel := context.WithTimeout(provCtx, time.Second)
	defer provCancel()
	mergedDeadline := withMergedLoadContext(loadCtx, baseDB.WithContext(provDeadlineCtx))
	if mergedDeadline.Statement.Context.Value(keyA{}) != "from-provider" {
		t.Fatal("expected provider value with deadline")
	}
	if _, hasDeadline := mergedDeadline.Statement.Context.Deadline(); !hasDeadline {
		t.Fatal("expected provider deadline to be preserved")
	}
}
