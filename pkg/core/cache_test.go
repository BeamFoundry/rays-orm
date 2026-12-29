package core_test

import (
	"bytes"
	"context"
	"reflect"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/BeamFoundry/rays-cache/pkg/cache"
	cachecore "github.com/BeamFoundry/rays-cache/pkg/core"
	cachetesting "github.com/BeamFoundry/rays-cache/pkg/testing"
	. "github.com/BeamFoundry/rays-orm/pkg/core"
	. "github.com/BeamFoundry/rays-orm/pkg/util"
	. "github.com/BeamFoundry/rays/pkg/core"
	. "github.com/BeamFoundry/rays/pkg/lang"
	. "github.com/BeamFoundry/rays/pkg/testing"
	. "github.com/BeamFoundry/rays/pkg/util/stream"
)

type cachedUserRepository struct {
	OrmRepository[User, uint]
	cachecore.Cacheable `Name:"cached_users" TTL:"5m" TxAware:"true" CacheNil:"true"`

	findByName           func(string) *User                   `@:"Cache{TTL=2m,CacheNil=true}"`
	findWithErrorByName  func(string) (*User, Error)          `@:"Cache{TTL=2m}"`
	findOneByUserName    func(string) Optional[*User]         `@:"Cache{TTL=2m,CacheNil=true}"`
	findAllByName        func(string, ...OrmQueryFunc) []User `@:"Cache{Region=cached_users.list,CacheNil=true}"`
	findUncachedByName   func(string) *User                   `@:"CacheSkip"`
	streamAllByName      func(string) Stream[User]            `@:"Cache"`
	queryAllByAgeBetween func(uint, uint) *gorm.DB            `@:"Cache"`
	evictByName          func(string) Error                   `@:"CacheEvict{Key=findByName}"`
	evictAll             func()                               `@:"CacheEvict{All=true}"`
}

type badTagCachedRepository struct {
	OrmRepository[User, uint]
	cachecore.Cacheable `TTL:"-5s"`
}

//nolint:unused // Inspected via reflection in PostConstruct
type badStandaloneEvictRepository struct {
	OrmRepository[User, uint]
	cachecore.Cacheable `Name:"bad_evict"`

	badEvict func() *User `@:"CacheEvict{All=true}"`
}

//nolint:unused // Referenced by badStructErrEvictRepository via reflection
type nonNilableErr struct{}

//nolint:unused // Satisfies error interface for badStructErrEvictRepository reflection test
func (nonNilableErr) Error() string { return "non-nilable" }

//nolint:unused // Inspected via reflection in PostConstruct
type badStructErrEvictRepository struct {
	OrmRepository[User, uint]
	cachecore.Cacheable `Name:"bad_struct_evict"`

	badEvict func() nonNilableErr `@:"CacheEvict{All=true}"`
}

type conflictResolverCachedRepository struct {
	OrmRepository[User, uint]
	cachecore.Cacheable `Name:"conflict_resolver"`
}

func (this *conflictResolverCachedRepository) GormTransactional(_ context.Context) GormTransactional {
	return nil
}

type invalidL2CachedRepository struct {
	OrmRepository[User, uint]
	cachecore.Cacheable `Name:"invalid_l2" L2:"unknown:primary"`
}

type fakeL2Engine struct {
	store cachecore.L2Store
}

func (this *fakeL2Engine) Store(_ string) (cachecore.L2Store, Error) {
	return this.store, nil
}

//nolint:unused // Inspected via reflection in PostConstruct
type conflictingL1FieldRepository struct {
	OrmRepository[User, uint]
	cachecore.Cacheable `Name:"l2_conflict" L2:"fake:primary"`

	findByName func(string) *User `@:"Cache{Region=l2_conflict.queries,L1Only=true}"`
}

//nolint:unused // Inspected via reflection in PostConstruct
type conflictingL1WithErrFieldRepository struct {
	OrmRepository[User, uint]
	cachecore.Cacheable `Name:"l2_conflict_err" L2:"fake:primary"`

	findByName func(string) (*User, Error) `@:"Cache{Region=l2_conflict_err.queries,L1Only=true}"`
}

type mismatchedPKCachedRepository struct {
	OrmRepository[User, uint64]
	cachecore.Cacheable `Name:"mismatched_pk_users" TTL:"5m" SaveMode:"AUTO"`
}

type mismatchedPKUpdateCachedRepository struct {
	OrmRepository[User, uint64]
	cachecore.Cacheable `Name:"mismatched_pk_update_users" TTL:"5m" SaveMode:"UPDATE"`
}

type invalidateModeCachedRepository struct {
	OrmRepository[User, uint]
	cachecore.Cacheable `Name:"invalidate_mode_users" TTL:"5m" SaveMode:"INVALIDATE"`
}

type collidingSplitUserRepoA struct {
	OrmRepository[User, uint]
	cachecore.Cacheable
}

type collidingSplitUserRepoB struct {
	OrmRepository[User, uint]
	cachecore.Cacheable
}

type isolatedSplitUserRepoA struct {
	OrmRepository[User, uint]
	cachecore.Cacheable `Name:"isolated_users_a" TTL:"5m"`
}

type isolatedSplitUserRepoB struct {
	OrmRepository[User, uint]
	cachecore.Cacheable `Name:"isolated_users_b" TTL:"5m"`
}

//nolint:unused // Inspected via reflection in PostConstruct
type collidingImplicitL1RepoA struct {
	OrmRepository[User, uint]
	cachecore.Cacheable `Name:"l1_imp_a" QueryRegion:"l1_imp_shared"`

	findByName func(string) *User `@:"Cache{L1Only=true}"`
}

type collidingImplicitL1RepoB struct {
	OrmRepository[User, uint]
	cachecore.Cacheable `Name:"l1_imp_b" QueryRegion:"l1_imp_shared.l1"`
}

//nolint:unused // Inspected via reflection in PostConstruct
type uncachedBuilderL1RepoA struct {
	OrmRepository[User, uint]
	cachecore.Cacheable `Name:"l1_builder_a" QueryRegion:"l1_builder_shared"`

	queryAllByAgeBetween func(uint, uint) *gorm.DB   `@:"Cache{L1Only=true}"`
	streamAllByName      func(string) Stream[User]   `@:"Cache{L1Only=true}"`
	findByName           func(string) (*User, error) `@:"Cache{L1Only=true}"`
}

type uncachedBuilderL1RepoB struct {
	OrmRepository[User, uint]
	cachecore.Cacheable `Name:"l1_builder_b" QueryRegion:"l1_builder_shared.l1"`
}

type splitCachedDBConfig struct {
	Configuration
	dbA *gorm.DB
	dbB *gorm.DB
}

func (this *splitCachedDBConfig) DB(ctx context.Context) *gorm.DB {
	if this.dbA == nil {
		this.dbA = openTestSQLiteDB()
		Expect(this.dbA.AutoMigrate(&User{})).NotTo(HaveOccurred())
	}
	if this.dbB == nil {
		this.dbB = openTestSQLiteDB()
		Expect(this.dbB.AutoMigrate(&User{})).NotTo(HaveOccurred())
	}
	repoType := OrmRepositoryTypeFromContext(ctx)
	if repoType == reflect.TypeFor[*collidingSplitUserRepoB]() ||
		repoType == reflect.TypeFor[*isolatedSplitUserRepoB]() ||
		repoType == reflect.TypeFor[*collidingImplicitL1RepoB]() ||
		repoType == reflect.TypeFor[*uncachedBuilderL1RepoB]() {
		return this.dbB
	}
	return this.dbA
}

type customProviderCtxKey struct{}

type customCtxGormTransactional struct {
	Component
	db *gorm.DB
}

var _ GormTransactional = &customCtxGormTransactional{}

func (this *customCtxGormTransactional) Start() Error     { return nil }
func (this *customCtxGormTransactional) Commit() Error    { return nil }
func (this *customCtxGormTransactional) Rollback() Error  { return nil }
func (this *customCtxGormTransactional) End()             {}
func (this *customCtxGormTransactional) SetError(_ Error) {}
func (this *customCtxGormTransactional) Error() Error     { return nil }
func (this *customCtxGormTransactional) Get() *gorm.DB {
	return this.db.WithContext(context.WithValue(context.Background(), customProviderCtxKey{}, "custom-provider-val"))
}

type queryCounterDB struct {
	db    *gorm.DB
	reads atomic.Int64
}

func openCountedSQLiteDB() *queryCounterDB {
	db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{})
	Expect(err).NotTo(HaveOccurred())
	Expect(db.AutoMigrate(&User{}, &Animal{})).NotTo(HaveOccurred())
	counter := &queryCounterDB{db: db}
	Expect(db.Callback().Query().After("gorm:query").Register("test:count_queries", func(_ *gorm.DB) {
		counter.reads.Add(1)
	})).NotTo(HaveOccurred())
	return counter
}

func newTestCacheManager(l2Engines map[string]cachecore.L2StoreEngine, clock cachecore.Clock) *cache.DefaultCacheManager {
	cm := cache.NewCacheManager(
		&cache.ManagerConfig{Defaults: cachecore.DefaultCacheConfig()},
		l2Engines,
		nil,
		OptionalEmpty[cachecore.InvalidationBus](),
		clock,
		GetContainer().LoggerForPackage("github.com/BeamFoundry/rays-orm/pkg/core"),
	)
	DeferCleanup(func() {
		Expect(cm.Close()).NotTo(HaveOccurred())
	})
	return cm
}

var _ = Describe("Repository Caching (rays-cache/pkg/repo)", func() {
	It("leaves non-Cacheable repositories uncached with nil Cache()", func() {
		GetContainer().Reset()
		counted := openCountedSQLiteDB()
		cm := newTestCacheManager(nil, nil)
		repo := &UserRepository{}

		AddBeamFor(counted.db)
		AddBeamFor(cm)
		AddBeamFor(repo)
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

		Expect(repo.Cache()).To(BeNil())
		u, err := repo.Save(&User{Name: "Plain", UserName: "plain", Age: 21})
		Expect(err).NotTo(HaveOccurred())

		Expect(repo.FindById(u.ID).IsPresent()).To(BeTrue())
		Expect(repo.FindById(u.ID).IsPresent()).To(BeTrue())
		Expect(counted.reads.Load()).To(Equal(int64(2)))
	})

	It("logs a warning and runs uncached when Cacheable is embedded without a CacheManager beam", func() {
		GetContainer().Reset()
		var buf bytes.Buffer
		GetLogger().SetOutput(&buf)
		DeferCleanup(func() {
			GetLogger().SetOutput(GinkgoWriter)
		})

		counted := openCountedSQLiteDB()
		repo := &cachedUserRepository{}
		AddBeamFor(counted.db)
		AddBeamFor(repo)
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

		Expect(repo.Cache()).To(BeNil())
		Expect(buf.String()).To(ContainSubstring("no CacheManager beam is registered"))

		u, err := repo.Save(&User{Name: "NoCM", UserName: "nocm", Age: 22})
		Expect(err).NotTo(HaveOccurred())
		Expect(repo.FindById(u.ID).IsPresent()).To(BeTrue())
		Expect(repo.FindById(u.ID).IsPresent()).To(BeTrue())
		Expect(counted.reads.Load()).To(Equal(int64(2)))

		// Standalone @:"CacheEvict" fields are bound to safe no-ops even when uncached
		Expect(repo.evictByName("NoCM")).NotTo(HaveOccurred())
		Expect(func() { repo.evictAll() }).NotTo(Panic())
	})

	It("caches FindById, Save, SaveAll, Delete, DeleteById, negative misses, and falls back safely on DB/cache errors", func() {
		GetContainer().Reset()
		clock := cachetesting.NewFakeClock(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
		counted := openCountedSQLiteDB()
		cm := newTestCacheManager(nil, clock)
		repo := &cachedUserRepository{}

		AddBeamFor(counted.db)
		AddBeamFor(cm)
		AddBeamFor(repo)
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

		Expect(repo.Cache()).NotTo(BeNil())

		// Save warms entity cache
		saved, err := repo.Save(&User{Name: "Alice", UserName: "alice", Age: 30})
		Expect(err).NotTo(HaveOccurred())
		Expect(counted.reads.Load()).To(Equal(int64(0)))

		// FindById hits warmed cache (0 DB reads)
		found, ok := repo.FindById(saved.ID).Get()
		Expect(ok).To(BeTrue())
		Expect(found.Name).To(Equal("Alice"))
		Expect(counted.reads.Load()).To(Equal(int64(0)))

		// Negative caching on missing ID (1 DB read, second call hits negative cache)
		Expect(repo.FindById(9999).IsPresent()).To(BeFalse())
		Expect(repo.FindById(9999).IsPresent()).To(BeFalse())
		Expect(counted.reads.Load()).To(Equal(int64(1)))

		// SaveAll warms multiple entries and invalidates query caches
		batch, err := repo.SaveAll([]*User{
			{Name: "Bob", UserName: "bob", Age: 25},
			{Name: "Carol", UserName: "carol", Age: 28},
		})
		Expect(err).NotTo(HaveOccurred())
		readsBefore := counted.reads.Load()
		bFound, ok := repo.FindById(batch[0].ID).Get()
		Expect(ok).To(BeTrue())
		Expect(bFound.Name).To(Equal("Bob"))
		Expect(counted.reads.Load()).To(Equal(readsBefore))

		// Delete evicts entity cache
		Expect(repo.Delete(batch[0])).NotTo(HaveOccurred())
		Expect(repo.FindById(batch[0].ID).IsPresent()).To(BeFalse())

		// DeleteById evicts entity cache
		Expect(repo.DeleteById(batch[1].ID)).NotTo(HaveOccurred())
		Expect(repo.FindById(batch[1].ID).IsPresent()).To(BeFalse())

		// Raw Query() mutation + manual Cache().InvalidateAll
		Expect(repo.Query().Where("id = ?", saved.ID).Update("name", "AliceUpdated").Error).NotTo(HaveOccurred())
		cachedBefore, ok := repo.FindById(saved.ID).Get()
		Expect(ok).To(BeTrue())
		Expect(cachedBefore.Name).To(Equal("Alice"))

		Expect(repo.Cache().InvalidateAll(context.Background())).NotTo(HaveOccurred())
		reloaded, ok := repo.FindById(saved.ID).Get()
		Expect(ok).To(BeTrue())
		Expect(reloaded.Name).To(Equal("AliceUpdated"))

		// Cache backend error (closed entity cache) falls back cleanly to DB
		Expect(repo.Cache().EntityCache().Close()).NotTo(HaveOccurred())
		fallbackUser, ok := repo.FindById(saved.ID).Get()
		Expect(ok).To(BeTrue())
		Expect(fallbackUser.Name).To(Equal("AliceUpdated"))

		// Write errors on cached repositories propagate cleanly
		Expect(counted.db.Migrator().DropTable(&User{})).NotTo(HaveOccurred())
		_, err = repo.Save(&User{Name: "Err"})
		Expect(err).To(HaveOccurred())
		_, err = repo.SaveAll([]*User{{Name: "Err"}})
		Expect(err).To(HaveOccurred())
		Expect(repo.Delete(&User{ID: 1})).To(HaveOccurred())
		Expect(repo.DeleteById(1)).To(HaveOccurred())
	})

	It("does not negative-cache database errors in FindById or derived queries without Error returns", func() {
		GetContainer().Reset()
		counted := openCountedSQLiteDB()
		cm := newTestCacheManager(nil, nil)
		repo := &cachedUserRepository{}

		AddBeamFor(counted.db)
		AddBeamFor(cm)
		AddBeamFor(repo)
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

		// Drop users table to simulate SQL/DB failures (not ErrRecordNotFound)
		Expect(counted.db.Migrator().DropTable(&User{})).NotTo(HaveOccurred())
		counted.reads.Store(0)

		Expect(repo.FindById(1).IsPresent()).To(BeFalse())
		Expect(counted.reads.Load()).To(Equal(int64(1)))

		// Derived queries without Error return (*T, Optional[*T], []T) must NOT cache DB failures
		Expect(repo.findByName("Recovered")).To(BeNil())
		Expect(repo.findOneByUserName("rec").IsPresent()).To(BeFalse())
		Expect(repo.findAllByName("Recovered")).To(BeEmpty())

		// Recreate table and insert row; because DB errors were NOT cached, all queries succeed immediately
		Expect(counted.db.AutoMigrate(&User{})).NotTo(HaveOccurred())
		Expect(counted.db.Create(&User{ID: 1, Name: "Recovered", UserName: "rec", Age: 40}).Error).NotTo(HaveOccurred())

		u, ok := repo.FindById(1).Get()
		Expect(ok).To(BeTrue())
		Expect(u.Name).To(Equal("Recovered"))

		Expect(repo.findByName("Recovered")).NotTo(BeNil())
		Expect(repo.findOneByUserName("rec").IsPresent()).To(BeTrue())
		Expect(repo.findAllByName("Recovered")).To(HaveLen(1))
	})

	It("caches derived queries, honors CacheSkip/CacheEvict, and bypasses Stream, *gorm.DB, and dynamic OrmQueryFunc", func() {
		GetContainer().Reset()
		counted := openCountedSQLiteDB()
		cm := newTestCacheManager(nil, nil)
		repo := &cachedUserRepository{}

		AddBeamFor(counted.db)
		AddBeamFor(cm)
		AddBeamFor(repo)
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

		_, err := repo.Save(&User{Name: "Alice", UserName: "alice", Age: 30})
		Expect(err).NotTo(HaveOccurred())
		counted.reads.Store(0)

		// 1. Cached derived *T query
		u1 := repo.findByName("Alice")
		Expect(u1).NotTo(BeNil())
		Expect(counted.reads.Load()).To(Equal(int64(1)))
		u2 := repo.findByName("Alice")
		Expect(u2).NotTo(BeNil())
		Expect(u2.Name).To(Equal("Alice"))
		Expect(counted.reads.Load()).To(Equal(int64(1)))

		// 1b. Cached derived (*T, Error) query
		ue1, uErr := repo.findWithErrorByName("Alice")
		Expect(uErr).NotTo(HaveOccurred())
		Expect(ue1).NotTo(BeNil())
		Expect(counted.reads.Load()).To(Equal(int64(2)))
		ue2, uErr := repo.findWithErrorByName("Alice")
		Expect(uErr).NotTo(HaveOccurred())
		Expect(ue2.Name).To(Equal("Alice"))
		Expect(counted.reads.Load()).To(Equal(int64(2)))

		// 2. Standalone @:"CacheEvict{Key=findByName}" evicts only that key
		Expect(repo.evictByName("Alice")).NotTo(HaveOccurred())
		Expect(repo.findByName("Alice")).NotTo(BeNil())
		Expect(counted.reads.Load()).To(Equal(int64(3)))

		// 3. Cached Optional[*T] query + negative caching
		Expect(repo.findOneByUserName("missing").IsPresent()).To(BeFalse())
		Expect(repo.findOneByUserName("missing").IsPresent()).To(BeFalse())
		Expect(counted.reads.Load()).To(Equal(int64(4)))

		// 4. Variadic ...OrmQueryFunc: empty variadic caches, non-empty bypasses cache
		list1 := repo.findAllByName("Alice")
		Expect(list1).To(HaveLen(1))
		Expect(counted.reads.Load()).To(Equal(int64(5)))
		list2 := repo.findAllByName("Alice")
		Expect(list2).To(HaveLen(1))
		Expect(counted.reads.Load()).To(Equal(int64(5)))

		listDyn := repo.findAllByName("Alice", OrderByDesc("id"))
		Expect(listDyn).To(HaveLen(1))
		Expect(counted.reads.Load()).To(Equal(int64(6)))

		// 5. @:"CacheSkip" always hits DB
		Expect(repo.findUncachedByName("Alice")).NotTo(BeNil())
		Expect(repo.findUncachedByName("Alice")).NotTo(BeNil())
		Expect(counted.reads.Load()).To(Equal(int64(8)))

		// 6. Stream[T] bypasses cache
		Expect(repo.streamAllByName("Alice").ToSlice()).To(HaveLen(1))
		Expect(repo.streamAllByName("Alice").ToSlice()).To(HaveLen(1))
		Expect(counted.reads.Load()).To(Equal(int64(10)))

		// 7. *gorm.DB query builder is never cached
		var rows1 []User
		Expect(repo.queryAllByAgeBetween(20, 40).Find(&rows1).Error).NotTo(HaveOccurred())
		Expect(rows1).To(HaveLen(1))
		var rows2 []User
		Expect(repo.queryAllByAgeBetween(20, 40).Find(&rows2).Error).NotTo(HaveOccurred())
		Expect(rows2).To(HaveLen(1))
		Expect(counted.reads.Load()).To(Equal(int64(12)))

		// 8. Standalone @:"CacheEvict{All=true}" clears entity and query caches
		repo.evictAll()
		Expect(repo.findByName("Alice")).NotTo(BeNil())
		Expect(counted.reads.Load()).To(Equal(int64(13)))
	})

	It("coordinates cache read-bypass and post-commit invalidation with Rays TransactionManager", func() {
		GetContainer().Reset()
		counted := openCountedSQLiteDB()
		cm := newTestCacheManager(nil, nil)
		repo := &cachedUserRepository{}

		AddBeamFor(counted.db)
		AddBeamFor(cm)
		AddBeamFor(repo)
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

		txMgr := GetBeamDefaultInstance[TransactionManager]()

		saved, err := repo.Save(&User{Name: "Initial", UserName: "init", Age: 20})
		Expect(err).NotTo(HaveOccurred())
		Expect(repo.findByName("Initial")).NotTo(BeNil())

		// Rollback path: reads inside tx see uncommitted writes; ordinary rollback leaves prior cache intact
		Expect(txMgr.Transactional(func() Error {
			saved.Name = "RolledBack"
			_, saveErr := repo.Save(saved)
			Expect(saveErr).NotTo(HaveOccurred())
			// Second write in same tx hits MarkPartialCommitHook deduplication path
			saved.Age = 21
			_, saveErr = repo.Save(saved)
			Expect(saveErr).NotTo(HaveOccurred())

			inTx, ok := repo.FindById(saved.ID).Get()
			Expect(ok).To(BeTrue())
			Expect(inTx.Name).To(Equal("RolledBack"))
			return NewError("ForceRollback", "abort tx")
		})).To(HaveOccurred())

		afterRollback, ok := repo.FindById(saved.ID).Get()
		Expect(ok).To(BeTrue())
		Expect(afterRollback.Name).To(Equal("Initial"))

		// Commit path: SaveMode=AUTO invalidates entity & query caches on AfterCommit (End())
		ctx := context.WithValue(context.Background(), tenantKey, "req-1")
		txMgr.SetContext(ctx)
		defer txMgr.ClearContext()

		Expect(txMgr.Transactional(func() Error {
			saved.Name = "Committed"
			_, saveErr := repo.Save(saved)
			return saveErr
		})).NotTo(HaveOccurred())

		afterCommit, ok := repo.FindById(saved.ID).Get()
		Expect(ok).To(BeTrue())
		Expect(afterCommit.Name).To(Equal("Committed"))
		Expect(repo.findByName("Initial")).To(BeNil())
		Expect(repo.findByName("Committed")).NotTo(BeNil())
	})

	It("invalidates caches for committed DBs after a partial multi-database commit and isolates split-DB regions", func() {
		// 1. Cross-database region collision without distinct Cacheable Name tags fails fast
		GetContainer().Reset()
		AddBeamFor(&splitCachedDBConfig{})
		AddBeamFor(newTestCacheManager(nil, nil))
		AddBeamFor(&collidingSplitUserRepoA{})
		AddBeamFor(&collidingSplitUserRepoB{})
		GetContainer().EnableScanning()
		collisionErr := GetContainer().Initialize()
		Expect(collisionErr).To(HaveOccurred())
		Expect(collisionErr.Name()).To(Equal("IllegalStateError"))

		// 1b. Cross-database collision on implicit .l1 query region also fails fast
		GetContainer().Reset()
		AddBeamFor(&splitCachedDBConfig{})
		AddBeamFor(newTestCacheManager(nil, nil))
		AddBeamFor(&collidingImplicitL1RepoA{})
		AddBeamFor(&collidingImplicitL1RepoB{})
		GetContainer().EnableScanning()
		l1CollisionErr := GetContainer().Initialize()
		Expect(l1CollisionErr).To(HaveOccurred())
		Expect(l1CollisionErr.Name()).To(Equal("IllegalStateError"))

		// 1c. Uncached *gorm.DB and Stream[T] fields do not falsely reserve implicit .l1 regions
		GetContainer().Reset()
		AddBeamFor(&splitCachedDBConfig{})
		AddBeamFor(newTestCacheManager(nil, nil))
		AddBeamFor(&uncachedBuilderL1RepoA{})
		AddBeamFor(&uncachedBuilderL1RepoB{})
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

		// 2. Distinct Cacheable Name tags isolate split-DB caches and handle partial multi-DB commit
		GetContainer().Reset()
		repoA := &isolatedSplitUserRepoA{}
		repoB := &isolatedSplitUserRepoB{}
		AddBeamFor(&splitCachedDBConfig{})
		AddBeamFor(newTestCacheManager(nil, nil))
		AddBeamFor(repoA)
		AddBeamFor(repoB)
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

		uA, err := repoA.Save(&User{Name: "A-v1", UserName: "a1", Age: 10})
		Expect(err).NotTo(HaveOccurred())
		uB, err := repoB.Save(&User{Name: "B-v1", UserName: "b1", Age: 20})
		Expect(err).NotTo(HaveOccurred())

		// Isolated caches: same ID 1 returns different entities from each repository
		gotA, ok := repoA.FindById(uA.ID).Get()
		Expect(ok).To(BeTrue())
		Expect(gotA.Name).To(Equal("A-v1"))
		gotB, ok := repoB.FindById(uB.ID).Get()
		Expect(ok).To(BeTrue())
		Expect(gotB.Name).To(Equal("B-v1"))

		// Partial multi-DB commit: dbA commits cleanly while dbB fails commit
		txMgr := GetBeamDefaultInstance[TransactionManager]()
		Expect(txMgr.Start()).To(Succeed())
		uA.Name = "A-v2-committed"
		_, err = repoA.Save(uA)
		Expect(err).NotTo(HaveOccurred())
		uB.Name = "B-v2-failed"
		_, err = repoB.Save(uB)
		Expect(err).NotTo(HaveOccurred())
		// End dbB's SQLite tx early so dbA commits cleanly while dbB's Commit() fails (partial multi-DB commit)
		Expect(repoB.Query().Exec("ROLLBACK").Error).NotTo(HaveOccurred())
		Expect(txMgr.Commit()).To(HaveOccurred())
		txMgr.End()

		// repoA's cache was invalidated on AfterRollback because dbA committed -> reads fresh A-v2-committed
		reloadedA, ok := repoA.FindById(uA.ID).Get()
		Expect(ok).To(BeTrue())
		Expect(reloadedA.Name).To(Equal("A-v2-committed"))
		// repoB rolled back -> still B-v1
		reloadedB, ok := repoB.FindById(uB.ID).Get()
		Expect(ok).To(BeTrue())
		Expect(reloadedB.Name).To(Equal("B-v1"))

		// Also cover partial-commit InvalidateAll error logging when entity cache is closed
		Expect(txMgr.Start()).To(Succeed())
		uA.Name = "A-v3"
		_, err = repoA.Save(uA)
		Expect(err).NotTo(HaveOccurred())
		uB.Name = "B-v3"
		_, err = repoB.Save(uB)
		Expect(err).NotTo(HaveOccurred())
		Expect(repoA.Cache().EntityCache().Close()).NotTo(HaveOccurred())
		Expect(repoB.Query().Exec("ROLLBACK").Error).NotTo(HaveOccurred())
		Expect(txMgr.Commit()).To(HaveOccurred())
		txMgr.End()
	})

	It("invalidates entity cache when Save/SaveAll cannot extract primary keys and handles SaveMode variants", func() {
		GetContainer().Reset()
		db := openTestSQLiteDB()
		Expect(db.AutoMigrate(&User{})).NotTo(HaveOccurred())
		cm := newTestCacheManager(nil, nil)
		repoAuto := &mismatchedPKCachedRepository{}
		repoUpdate := &mismatchedPKUpdateCachedRepository{}
		repoInv := &invalidateModeCachedRepository{}

		AddBeamFor(db)
		AddBeamFor(cm)
		AddBeamFor(repoAuto)
		AddBeamFor(repoUpdate)
		AddBeamFor(repoInv)
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

		u := &User{Name: "Orig", UserName: "orig", Age: 15}
		Expect(db.Create(u).Error).NotTo(HaveOccurred())

		// Warm entity cache via FindById(uint64)
		got, ok := repoAuto.FindById(uint64(u.ID)).Get()
		Expect(ok).To(BeTrue())
		Expect(got.Name).To(Equal("Orig"))

		// Save with unextractable PK (uint vs uint64) invalidates entity cache instead of leaving stale Orig
		u.Name = "UpdatedViaSave"
		_, err := repoAuto.Save(u)
		Expect(err).NotTo(HaveOccurred())
		got, ok = repoAuto.FindById(uint64(u.ID)).Get()
		Expect(ok).To(BeTrue())
		Expect(got.Name).To(Equal("UpdatedViaSave"))

		// SaveAll with unextractable PK also invalidates entity cache
		u.Name = "UpdatedViaSaveAll"
		_, err = repoAuto.SaveAll([]*User{u})
		Expect(err).NotTo(HaveOccurred())
		got, ok = repoAuto.FindById(uint64(u.ID)).Get()
		Expect(ok).To(BeTrue())
		Expect(got.Name).To(Equal("UpdatedViaSaveAll"))

		// SaveMode=UPDATE inside tx defers fallback entity-cache clear until AfterCommit
		txMgr := GetBeamDefaultInstance[TransactionManager]()
		gotU, ok := repoUpdate.FindById(uint64(u.ID)).Get()
		Expect(ok).To(BeTrue())
		Expect(gotU.Name).To(Equal("UpdatedViaSaveAll"))

		Expect(txMgr.Transactional(func() Error {
			u.Name = "UpdatedInTx"
			_, saveErr := repoUpdate.Save(u)
			return saveErr
		})).NotTo(HaveOccurred())

		gotU, ok = repoUpdate.FindById(uint64(u.ID)).Get()
		Expect(ok).To(BeTrue())
		Expect(gotU.Name).To(Equal("UpdatedInTx"))

		// SaveMode=INVALIDATE skips redundant fallback clear path
		_, err = repoInv.Save(&User{Name: "InvMode", UserName: "inv", Age: 18})
		Expect(err).NotTo(HaveOccurred())

		// Fallback entity cache clear logs warning when entity cache is closed
		Expect(repoAuto.Cache().EntityCache().Close()).NotTo(HaveOccurred())
		_, err = repoAuto.Save(u)
		Expect(err).NotTo(HaveOccurred())
	})

	It("preserves context values from custom GormTransactional providers on both direct and cached FindById", func() {
		GetContainer().Reset()
		db := openTestSQLiteDB()
		Expect(db.AutoMigrate(&User{})).NotTo(HaveOccurred())

		var seenCtxVals []any
		Expect(db.Callback().Query().Before("gorm:query").Register("test:capture_ctx", func(txDB *gorm.DB) {
			if txDB.Statement != nil && txDB.Statement.Context != nil {
				seenCtxVals = append(seenCtxVals, txDB.Statement.Context.Value(customProviderCtxKey{}))
			}
		})).NotTo(HaveOccurred())

		u := &User{Name: "CtxUser", UserName: "ctxuser", Age: 33}
		Expect(db.Create(u).Error).NotTo(HaveOccurred())

		customTx := &customCtxGormTransactional{db: db}
		repo := &cachedUserRepository{}
		AddBeamFor(db)
		AddBeamFor(customTx)
		AddBeamFor(newTestCacheManager(nil, nil))
		AddBeamFor(repo)
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

		// Cached miss: preserves custom provider context
		seenCtxVals = nil
		got, ok := repo.FindById(u.ID).Get()
		Expect(ok).To(BeTrue())
		Expect(got.Name).To(Equal("CtxUser"))
		Expect(seenCtxVals).To(Equal([]any{"custom-provider-val"}))

		// Direct path (active tx bypass) + write with non-tracker custom provider
		txMgr := GetBeamDefaultInstance[TransactionManager]()
		seenCtxVals = nil
		Expect(txMgr.Transactional(func() Error {
			inTx, present := repo.FindById(u.ID).Get()
			Expect(present).To(BeTrue())
			Expect(inTx.Name).To(Equal("CtxUser"))
			_, saveErr := repo.Save(inTx)
			return saveErr
		})).NotTo(HaveOccurred())
		Expect(seenCtxVals).To(Equal([]any{"custom-provider-val"}))
	})

	It("fails fast in PostConstruct on invalid tags, resolver conflicts, cache creation errors, invalid standalone evict, and WrapQueryFunc errors", func() {
		// 1. Malformed Cacheable tag fails fast even without CacheManager
		GetContainer().Reset()
		AddBeamFor(openTestSQLiteDB())
		AddBeamFor(&badTagCachedRepository{})
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).To(HaveOccurred())

		// 2. Combining Cacheable with GormTransactionalResolver fails fast
		GetContainer().Reset()
		AddBeamFor(openTestSQLiteDB())
		AddBeamFor(&conflictResolverCachedRepository{})
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).To(HaveOccurred())

		// 3. Invalid standalone @:"CacheEvict" return signatures fail fast (non-error & non-nilable struct error)
		GetContainer().Reset()
		AddBeamFor(openTestSQLiteDB())
		AddBeamFor(&badStandaloneEvictRepository{})
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).To(HaveOccurred())

		GetContainer().Reset()
		AddBeamFor(openTestSQLiteDB())
		AddBeamFor(&badStructErrEvictRepository{})
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).To(HaveOccurred())

		// 4. NewRepositoryCache failure (unknown L2 provider) fails fast
		GetContainer().Reset()
		AddBeamFor(openTestSQLiteDB())
		AddBeamFor(newTestCacheManager(nil, nil))
		AddBeamFor(&invalidL2CachedRepository{})
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).To(HaveOccurred())

		// 5. WrapQueryFunc failure on both no-Error and with-Error derived fields fails fast
		GetContainer().Reset()
		l2Store := cachetesting.NewFakeL2Store("fake:primary", nil)
		cm := newTestCacheManager(map[string]cachecore.L2StoreEngine{
			"fake": &fakeL2Engine{store: l2Store},
		}, nil)
		AddBeamFor(openTestSQLiteDB())
		AddBeamFor(cm)
		AddBeamFor(&conflictingL1FieldRepository{})
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).To(HaveOccurred())

		GetContainer().Reset()
		cm2 := newTestCacheManager(map[string]cachecore.L2StoreEngine{
			"fake": &fakeL2Engine{store: l2Store},
		}, nil)
		AddBeamFor(openTestSQLiteDB())
		AddBeamFor(cm2)
		AddBeamFor(&conflictingL1WithErrFieldRepository{})
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).To(HaveOccurred())
	})
})
