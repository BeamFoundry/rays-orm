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

		// Query missing table with a bound secret via both First and Scan (RecorderParamsFilter)
		var row testSecretRow
		Expect(db.Where("token = ?", "super-secret-token").First(&row).Error).To(HaveOccurred())
		Expect(db.Table("missing_scan_rows").Where("token = ?", "scan-secret-token").Scan(&row).Error).To(HaveOccurred())

		out := buf.String()
		Expect(out).To(ContainSubstring("gorm info msg"))
		Expect(out).To(ContainSubstring("gorm warn msg"))
		Expect(out).To(ContainSubstring("gorm error msg"))
		Expect(out).To(ContainSubstring("SELECT slow_default"))
		Expect(out).NotTo(ContainSubstring("SELECT ignored_not_found"))
		Expect(out).To(ContainSubstring("token = ?"))
		Expect(out).NotTo(ContainSubstring("super-secret-token"))
		Expect(out).To(ContainSubstring("missing_scan_rows"))
		Expect(out).NotTo(ContainSubstring("scan-secret-token"))

		// Recorder.Interface caps callbacks at Warn (matching stock GORM's Recorder)
		buf.Reset()
		gormlogger.Recorder.Info(ctx, "recorder info suppressed")
		gormlogger.Recorder.Warn(ctx, "recorder warn visible")
		recOut := buf.String()
		Expect(recOut).NotTo(ContainSubstring("recorder info suppressed"))
		Expect(recOut).To(ContainSubstring("recorder warn visible"))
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
		Expect(db.Table("missing_scan_rows").Where("token = ?", "dev-scan-token").Scan(&row).Error).To(HaveOccurred())

		out := buf.String()
		Expect(out).To(ContainSubstring("SELECT traced_all"))
		Expect(out).NotTo(ContainSubstring("slow sql query"))
		Expect(out).To(ContainSubstring("SELECT logged_not_found"))
		Expect(out).To(ContainSubstring("dev-visible-token"))
		Expect(out).To(ContainSubstring("dev-scan-token"))

		// Shutdown runs PreDestroy, restoring secure baseline defaults (parameterizedQueries=true)
		Expect(GetContainer().Shutdown()).To(Succeed())
		buf.Reset()
		Expect(db.Where("token = ?", "post-shutdown-secret").First(&row).Error).To(HaveOccurred())
		afterShutdown := buf.String()
		Expect(afterShutdown).To(ContainSubstring("token = ?"))
		Expect(afterShutdown).NotTo(ContainSubstring("post-shutdown-secret"))
	})

	It("honors per-session LogMode ceilings (Silent, Error, Warn, Info) before rendering SQL", func() {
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
			"slowThreshold":             "200ms",
			"ignoreRecordNotFoundError": true,
			"traceAll":                  true,
		}, "rays.gorm.logging")).NotTo(HaveOccurred())

		AddBeamFor(&stubDBConfig{})
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).To(Succeed())

		ctx := context.Background()

		// 1. Silent suppresses Info/Warn/Error and Trace without calling fc()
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

		// 2. Error suppresses Info, Warn, slow queries, ignored ErrRecordNotFound, and traceAll
		buf.Reset()
		errMode := gormlogger.Default.LogMode(gormlogger.Error)
		errMode.Info(ctx, "err_mode info")
		errMode.Warn(ctx, "err_mode warn")
		errMode.Error(ctx, "err_mode error")

		errModeFcCalled := false
		errMode.Trace(ctx, time.Now().Add(-300*time.Millisecond), func() (string, int64) {
			errModeFcCalled = true
			return "SELECT err_mode_slow", 1
		}, nil)
		errMode.Trace(ctx, time.Now().Add(-300*time.Millisecond), func() (string, int64) {
			errModeFcCalled = true
			return "SELECT err_mode_not_found", 0
		}, gorm.ErrRecordNotFound)
		Expect(errModeFcCalled).To(BeFalse())

		errMode.Trace(ctx, time.Now(), func() (string, int64) {
			return "SELECT err_mode_failed", 0
		}, errors.New("boom"))
		errOut := buf.String()
		Expect(errOut).NotTo(ContainSubstring("err_mode info"))
		Expect(errOut).NotTo(ContainSubstring("err_mode warn"))
		Expect(errOut).To(ContainSubstring("err_mode error"))
		Expect(errOut).To(ContainSubstring("SELECT err_mode_failed"))

		// 3. Warn suppresses Info and traceAll, while still allowing Warn, slow queries, and errors
		buf.Reset()
		warnMode := gormlogger.Default.LogMode(gormlogger.Warn)
		warnMode.Info(ctx, "warn_mode info")
		warnMode.Warn(ctx, "warn_mode warn")

		warnModeFastCalled := false
		warnMode.Trace(ctx, time.Now(), func() (string, int64) {
			warnModeFastCalled = true
			return "SELECT warn_mode_fast_trace", 1
		}, nil)
		Expect(warnModeFastCalled).To(BeFalse())

		warnMode.Trace(ctx, time.Now().Add(-300*time.Millisecond), func() (string, int64) {
			return "SELECT warn_mode_slow", 1
		}, nil)
		warnMode.Trace(ctx, time.Now(), func() (string, int64) {
			return "SELECT warn_mode_failed", 0
		}, errors.New("warn boom"))
		warnOut := buf.String()
		Expect(warnOut).NotTo(ContainSubstring("warn_mode info"))
		Expect(warnOut).To(ContainSubstring("warn_mode warn"))
		Expect(warnOut).To(ContainSubstring("SELECT warn_mode_slow"))
		Expect(warnOut).To(ContainSubstring("SELECT warn_mode_failed"))
	})

	It("enables query tracing on LogMode(Info) when traceAll is false", func() {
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
			"traceAll": false,
		}, "rays.gorm.logging")).NotTo(HaveOccurred())

		AddBeamFor(&stubDBConfig{})
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).To(Succeed())

		ctx := context.Background()

		// Fast successful query is NOT traced before LogMode(Info)
		gormlogger.Default.Trace(ctx, time.Now(), func() (string, int64) {
			return "SELECT not_traced_default", 1
		}, nil)
		Expect(buf.String()).NotTo(ContainSubstring("SELECT not_traced_default"))

		// Switching to LogMode(Info) (even from Silent, as db.Debug() does) enables query tracing
		debug := gormlogger.Default.LogMode(gormlogger.Silent).LogMode(gormlogger.Info)
		debug.Trace(ctx, time.Now(), func() (string, int64) {
			return "SELECT debug_session", 1
		}, nil)
		Expect(buf.String()).To(ContainSubstring("SELECT debug_session"))
	})
})
