package autoconfig_test

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	_ "github.com/BeamFoundry/rays"
	. "github.com/BeamFoundry/rays/pkg/core"
	. "github.com/BeamFoundry/rays/pkg/lang"
	. "github.com/BeamFoundry/rays/pkg/testing"

	_ "github.com/BeamFoundry/rays-orm"
	. "github.com/BeamFoundry/rays-orm/pkg/core"
	. "github.com/BeamFoundry/rays-orm/pkg/tx"
)

func TestAutoconfig(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Autoconfig Suite")
}

type stubDBConfig struct {
	Configuration
}

func (this *stubDBConfig) DB() *gorm.DB {
	return &gorm.DB{}
}

type customGormTransactional struct {
	Component
}

var _ GormTransactional = &customGormTransactional{}

func (this *customGormTransactional) Start() Error     { return nil }
func (this *customGormTransactional) Commit() Error    { return nil }
func (this *customGormTransactional) Rollback() Error  { return nil }
func (this *customGormTransactional) End()             {}
func (this *customGormTransactional) SetError(_ Error) {}
func (this *customGormTransactional) Error() Error     { return nil }
func (this *customGormTransactional) Get() *gorm.DB    { return &gorm.DB{} }

type testSecretRow struct {
	Token string
	ID    uint `gorm:"primarykey"`
}

var _ = Describe("GormConfiguration", func() {
	It("auto-configures GormTransactionalManager when no GormTransactional beam is present", func() {
		AddBeamFor(&stubDBConfig{})
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).To(Succeed())

		tx := GetBeamScopedInstance[GormTransactional]()
		Expect(tx).To(BeAssignableToTypeOf(&GormTransactionalManager{}))
	})

	It("backs off when a custom GormTransactional beam is registered", func() {
		AddBeamFor(&stubDBConfig{})
		AddBeamFor(&customGormTransactional{})
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).To(Succeed())

		tx := GetBeamScopedInstance[GormTransactional]()
		Expect(tx).To(BeAssignableToTypeOf(&customGormTransactional{}))
	})

	It("routes gormlogger.Default through Rays LoggerForPackage(gorm.io/gorm) with secure defaults", func() {
		var buf bytes.Buffer
		GetLogger().SetOutput(&buf)
		DeferCleanup(func() {
			GetLogger().SetOutput(GinkgoWriter)
		})

		Expect(GetContainer().LoadConfigAt(map[string]any{
			"level": "DEBUG",
			"color": "OFF",
			"loggers": map[string]any{
				"gorm.io/gorm": "INFO",
			},
		}, "rays.logging")).NotTo(HaveOccurred())

		AddBeamFor(&stubDBConfig{})
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).To(Succeed())

		ctx := context.Background()
		gormlogger.Default.Info(ctx, "gorm info msg")
		gormlogger.Default.Warn(ctx, "gorm warn msg")
		gormlogger.Default.Error(ctx, "gorm error msg")

		// Default slowThreshold is 200ms: queries exceeding 200ms log a slow query warning
		gormlogger.Default.Trace(ctx, time.Now().Add(-250*time.Millisecond), func() (string, int64) {
			return "SELECT slow_default", 1
		}, nil)
		// Default ignoreRecordNotFoundError is true
		gormlogger.Default.Trace(ctx, time.Now(), func() (string, int64) {
			return "SELECT ignored_not_found", 0
		}, gorm.ErrRecordNotFound)

		// Default parameterizedQueries is true: bound values are redacted even on SQL errors
		db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{})
		Expect(err).NotTo(HaveOccurred())
		sqlDB, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(sqlDB.Close)

		// Query missing table with a bound secret to trigger a real GORM SQL error
		var row testSecretRow
		Expect(db.Where("token = ?", "super-secret-token").First(&row).Error).To(HaveOccurred())

		out := buf.String()
		Expect(out).To(ContainSubstring("gorm info msg"))
		Expect(out).To(ContainSubstring("gorm warn msg"))
		Expect(out).To(ContainSubstring("gorm error msg"))
		Expect(out).To(ContainSubstring("SELECT slow_default"))
		Expect(out).NotTo(ContainSubstring("SELECT ignored_not_found"))
		Expect(out).To(ContainSubstring("token = ?"))
		Expect(out).NotTo(ContainSubstring("super-secret-token"))
	})

	It("applies rays.gorm.logging ConfigurationProperties overrides", func() {
		var buf bytes.Buffer
		GetLogger().SetOutput(&buf)
		DeferCleanup(func() {
			GetLogger().SetOutput(GinkgoWriter)
		})

		Expect(GetContainer().LoadConfigAt(map[string]any{
			"level": "DEBUG",
			"color": "OFF",
			"loggers": map[string]any{
				"gorm.io/gorm": "INFO",
			},
		}, "rays.logging")).NotTo(HaveOccurred())
		Expect(GetContainer().LoadConfigAt(map[string]any{
			"slowThreshold":             "0s",
			"ignoreRecordNotFoundError": false,
			"parameterizedQueries":      false,
			"traceAll":                  true,
		}, "rays.gorm.logging")).NotTo(HaveOccurred())

		AddBeamFor(&stubDBConfig{})
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).To(Succeed())

		ctx := context.Background()
		// With slowThreshold=0s and traceAll=true, a 250ms query logs as normal trace, not slow_query
		gormlogger.Default.Trace(ctx, time.Now().Add(-250*time.Millisecond), func() (string, int64) {
			return "SELECT traced_all", 1
		}, nil)
		// With ignoreRecordNotFoundError=false, ErrRecordNotFound is logged
		gormlogger.Default.Trace(ctx, time.Now(), func() (string, int64) {
			return "SELECT logged_not_found", 0
		}, gorm.ErrRecordNotFound)

		// With parameterizedQueries=false, bound values are rendered in SQL logs
		db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{})
		Expect(err).NotTo(HaveOccurred())
		sqlDB, err := db.DB()
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(sqlDB.Close)

		var row testSecretRow
		Expect(db.Where("token = ?", "dev-visible-token").First(&row).Error).To(HaveOccurred())

		out := buf.String()
		Expect(out).To(ContainSubstring("SELECT traced_all"))
		Expect(out).NotTo(ContainSubstring("slow sql query"))
		Expect(out).To(ContainSubstring("SELECT logged_not_found"))
		Expect(out).To(ContainSubstring("dev-visible-token"))
	})

	It("honors LogMode(Silent) before rendering SQL and allows re-enabling via LogMode(Info)", func() {
		var buf bytes.Buffer
		GetLogger().SetOutput(&buf)
		DeferCleanup(func() {
			GetLogger().SetOutput(GinkgoWriter)
		})

		Expect(GetContainer().LoadConfigAt(map[string]any{
			"level": "DEBUG",
			"color": "OFF",
			"loggers": map[string]any{
				"gorm.io/gorm": "INFO",
			},
		}, "rays.logging")).NotTo(HaveOccurred())

		AddBeamFor(&stubDBConfig{})
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).To(Succeed())

		ctx := context.Background()
		silent := gormlogger.Default.LogMode(gormlogger.Silent)
		silent.Info(ctx, "silent info")
		silent.Warn(ctx, "silent warn")
		silent.Error(ctx, "silent error")

		fcCalled := false
		silent.Trace(ctx, time.Now(), func() (string, int64) {
			fcCalled = true
			return "SELECT never_rendered", 0
		}, errors.New("silent sql error"))
		Expect(fcCalled).To(BeFalse())
		Expect(buf.String()).NotTo(ContainSubstring("silent"))

		// Switching back to LogMode(Info) (as db.Debug() does) re-enables tracing for that session
		debug := silent.LogMode(gormlogger.Info)
		debug.Trace(ctx, time.Now(), func() (string, int64) {
			return "SELECT debug_session", 1
		}, nil)
		Expect(buf.String()).To(ContainSubstring("SELECT debug_session"))
	})
})
