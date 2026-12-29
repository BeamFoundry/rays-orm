package core_test

import (
	"bytes"
	"context"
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
	findOneByUserName    func(string) Optional[*User]         `@:"Cache{TTL=2m,CacheNil=true}"`
	findAllByName        func(string, ...OrmQueryFunc) []User `@:"Cache{Region=cached_users.list}"`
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
		// Still cached until invalidated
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
	})

	It("does not negative-cache database errors in FindById and does not double-query on DB failure", func() {
		GetContainer().Reset()
		counted := openCountedSQLiteDB()
		cm := newTestCacheManager(nil, nil)
		repo := &cachedUserRepository{}

		AddBeamFor(counted.db)
		AddBeamFor(cm)
		AddBeamFor(repo)
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

		// Drop users table to simulate a SQL/DB failure (not ErrRecordNotFound)
		Expect(counted.db.Migrator().DropTable(&User{})).NotTo(HaveOccurred())
		counted.reads.Store(0)

		Expect(repo.FindById(1).IsPresent()).To(BeFalse())
		Expect(counted.reads.Load()).To(Equal(int64(1)))

		// Recreate table and insert row; because the DB error was NOT negative-cached, FindById succeeds immediately
		Expect(counted.db.AutoMigrate(&User{})).NotTo(HaveOccurred())
		Expect(counted.db.Create(&User{ID: 1, Name: "Recovered", UserName: "rec", Age: 40}).Error).NotTo(HaveOccurred())

		u, ok := repo.FindById(1).Get()
		Expect(ok).To(BeTrue())
		Expect(u.Name).To(Equal("Recovered"))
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

		// 2. Standalone @:"CacheEvict{Key=findByName}" evicts only that key
		Expect(repo.evictByName("Alice")).NotTo(HaveOccurred())
		Expect(repo.findByName("Alice")).NotTo(BeNil())
		Expect(counted.reads.Load()).To(Equal(int64(2)))

		// 3. Cached Optional[*T] query + negative caching
		Expect(repo.findOneByUserName("missing").IsPresent()).To(BeFalse())
		Expect(repo.findOneByUserName("missing").IsPresent()).To(BeFalse())
		Expect(counted.reads.Load()).To(Equal(int64(3)))

		// 4. Variadic ...OrmQueryFunc: empty variadic caches, non-empty bypasses cache
		list1 := repo.findAllByName("Alice")
		Expect(list1).To(HaveLen(1))
		Expect(counted.reads.Load()).To(Equal(int64(4)))
		list2 := repo.findAllByName("Alice")
		Expect(list2).To(HaveLen(1))
		Expect(counted.reads.Load()).To(Equal(int64(4)))

		listDyn := repo.findAllByName("Alice", OrderByDesc("id"))
		Expect(listDyn).To(HaveLen(1))
		Expect(counted.reads.Load()).To(Equal(int64(5)))

		// 5. @:"CacheSkip" always hits DB
		Expect(repo.findUncachedByName("Alice")).NotTo(BeNil())
		Expect(repo.findUncachedByName("Alice")).NotTo(BeNil())
		Expect(counted.reads.Load()).To(Equal(int64(7)))

		// 6. Stream[T] bypasses cache
		Expect(repo.streamAllByName("Alice").ToSlice()).To(HaveLen(1))
		Expect(repo.streamAllByName("Alice").ToSlice()).To(HaveLen(1))
		Expect(counted.reads.Load()).To(Equal(int64(9)))

		// 7. *gorm.DB query builder is never cached
		var rows1 []User
		Expect(repo.queryAllByAgeBetween(20, 40).Find(&rows1).Error).NotTo(HaveOccurred())
		Expect(rows1).To(HaveLen(1))
		var rows2 []User
		Expect(repo.queryAllByAgeBetween(20, 40).Find(&rows2).Error).NotTo(HaveOccurred())
		Expect(rows2).To(HaveLen(1))
		Expect(counted.reads.Load()).To(Equal(int64(11)))

		// 8. Standalone @:"CacheEvict{All=true}" clears entity and query caches
		repo.evictAll()
		Expect(repo.findByName("Alice")).NotTo(BeNil())
		Expect(counted.reads.Load()).To(Equal(int64(12)))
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
		// Warm query cache
		Expect(repo.findByName("Initial")).NotTo(BeNil())

		// Rollback path: reads inside tx see uncommitted writes; rollback preserves prior cache cleanly
		Expect(txMgr.Transactional(func() Error {
			saved.Name = "RolledBack"
			_, saveErr := repo.Save(saved)
			Expect(saveErr).NotTo(HaveOccurred())

			// TxAware read bypasses cache and sees uncommitted update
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

		// 3. Invalid standalone @:"CacheEvict" return signature fails fast
		GetContainer().Reset()
		AddBeamFor(openTestSQLiteDB())
		AddBeamFor(&badStandaloneEvictRepository{})
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).To(HaveOccurred())

		// 4. NewRepositoryCache failure (unknown L2 provider) fails fast
		GetContainer().Reset()
		AddBeamFor(openTestSQLiteDB())
		AddBeamFor(newTestCacheManager(nil, nil))
		AddBeamFor(&invalidL2CachedRepository{})
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).To(HaveOccurred())

		// 5. WrapQueryFunc failure (L1Only field targeting an existing L2-backed region) fails fast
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
	})
})
