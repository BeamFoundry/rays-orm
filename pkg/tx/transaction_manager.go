package tx

import (
	"sync/atomic"

	"github.com/timandy/routine"
	"gorm.io/gorm"

	. "github.com/BeamFoundry/rays-orm/pkg/core"
	. "github.com/BeamFoundry/rays/pkg/core"
	. "github.com/BeamFoundry/rays/pkg/lang"
)

type activeTxEntry struct {
	tx        *gorm.DB
	committed *atomic.Bool
	hooks     map[any]struct{}
}

var activeTransactions = routine.NewThreadLocal[map[*gorm.DB]*activeTxEntry]()

type GormTransactionalManager struct {
	driver    *gorm.DB           `@:"Inject"`
	txManager TransactionManager `@:"Inject"`
	logger    Logging            `@:"Inject"`
}

var _ GormTransactional = &GormTransactionalManager{}

func (this GormTransactionalManager) New() *GormTransactionalManager {
	return &this
}

// Driver returns the underlying [*gorm.DB] driver managed by this instance.
func (this *GormTransactionalManager) Driver() *gorm.DB {
	return this.driver
}

func (this *GormTransactionalManager) getActiveTxEntry() *activeTxEntry {
	if m := activeTransactions.Get(); m != nil {
		return m[this.driver]
	}
	return nil
}

func (this *GormTransactionalManager) getActiveTx() *gorm.DB {
	if entry := this.getActiveTxEntry(); entry != nil {
		return entry.tx
	}
	return nil
}

func (this *GormTransactionalManager) setActiveTx(tx *gorm.DB) {
	m := activeTransactions.Get()
	if m == nil {
		m = make(map[*gorm.DB]*activeTxEntry)
		activeTransactions.Set(m)
	}
	m[this.driver] = &activeTxEntry{
		tx:        tx,
		committed: &atomic.Bool{},
		hooks:     make(map[any]struct{}),
	}
}

// MarkPartialCommitHook records key once on the current goroutine's active transaction for this
// driver and returns its commit-outcome flag along with whether key was newly registered.
func (this *GormTransactionalManager) MarkPartialCommitHook(key any) (*atomic.Bool, bool) {
	entry := this.getActiveTxEntry()
	if entry == nil {
		return nil, false
	}
	if _, exists := entry.hooks[key]; exists {
		return entry.committed, false
	}
	entry.hooks[key] = struct{}{}
	return entry.committed, true
}

func (this *GormTransactionalManager) clearActiveTx() {
	if m := activeTransactions.Get(); m != nil {
		delete(m, this.driver)
		if len(m) == 0 {
			activeTransactions.Remove()
		}
	}
}

func (this *GormTransactionalManager) Start() Error {
	this.logger.Trace("Start Transaction", "db", this)
	tx := this.driver.WithContext(this.txManager.GetContext()).Begin()
	if tx.Error != nil {
		return NewErrorFrom(tx.Error)
	}
	this.setActiveTx(tx)
	return nil
}

func (this *GormTransactionalManager) Commit() Error {
	this.logger.Trace("Commit Transaction", "db", this)
	if entry := this.getActiveTxEntry(); entry != nil {
		if err := entry.tx.Commit().Error; err != nil {
			return NewErrorFrom(err)
		}
		entry.committed.Store(true)
	}
	return nil
}

func (this *GormTransactionalManager) Rollback() Error {
	this.logger.Trace("Rollback Transaction", "db", this)
	if tx := this.getActiveTx(); tx != nil {
		if err := tx.Rollback().Error; err != nil {
			return NewErrorFrom(err)
		}
	}
	return nil
}

func (this *GormTransactionalManager) Get() *gorm.DB {
	if tx := this.getActiveTx(); tx != nil {
		return tx.WithContext(this.txManager.GetContext())
	}
	if this.txManager.IsActive() {
		if err := this.txManager.Enlist(this); err != nil {
			db := this.driver.WithContext(this.txManager.GetContext())
			//nolint:errcheck // GORM AddError stores error on db.Error and returns it
			db.AddError(err)
			return db
		}
		return this.getActiveTx()
	}
	return this.driver.WithContext(this.txManager.GetContext())
}

func (this *GormTransactionalManager) End() {
	this.logger.Trace("Ending Transaction", "db", this)
	this.clearActiveTx()
}

func (this *GormTransactionalManager) SetError(err Error) {
	this.txManager.SetError(err)
}

func (this *GormTransactionalManager) Error() Error {
	return this.txManager.Error()
}
