package autoconfig_test

import (
	"bytes"
	"context"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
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

	It("routes gormlogger.Default through Rays LoggerForPackage(gorm.io/gorm)", func() {
		var buf bytes.Buffer
		GetLogger().SetOutput(&buf)
		DeferCleanup(func() {
			GetLogger().SetOutput(GinkgoWriter)
		})

		Expect(GetContainer().LoadConfigAt(map[string]any{
			"level": "DEBUG",
			"color": "OFF",
			"loggers": map[string]any{
				"gorm.io/gorm": "ERROR",
			},
		}, "rays.logging")).NotTo(HaveOccurred())

		AddBeamFor(&stubDBConfig{})
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).To(Succeed())

		gormlogger.Default.Warn(context.Background(), "suppressed gorm warning")
		gormlogger.Default.Error(context.Background(), "visible gorm error")

		out := buf.String()
		Expect(out).NotTo(ContainSubstring("suppressed gorm warning"))
		Expect(out).To(ContainSubstring("visible gorm error"))
	})
})
