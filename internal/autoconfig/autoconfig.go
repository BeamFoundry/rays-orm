package autoconfig

import (
	"context"

	"github.com/BeamFoundry/rays"
	sloggorm "github.com/orandin/slog-gorm"
	gormlogger "gorm.io/gorm/logger"

	. "github.com/BeamFoundry/rays-orm/pkg/core"
	. "github.com/BeamFoundry/rays-orm/pkg/tx"
	. "github.com/BeamFoundry/rays/pkg/core"
)

func init() {
	gormlogger.Default = sloggorm.New(
		sloggorm.WithHandler(
			rays.ApplicationContext().LoggerForPackage("gorm.io/gorm").Handler(),
		),
	)
}

type GormConfiguration struct {
	Configuration
}

var _, _ = any(&GormConfiguration{}).(Stereotype)

//nolint:revive // Rays Configuration methods require the anonymous condition struct as first argument
func (this *GormConfiguration) GormTransactional(
	_ struct {
		ConditionalOnMissingBeam
	},
	_ context.Context,
) GormTransactional {
	return GormTransactionalManager{}.New()
}
