// # Initialization
//
// This package should be imported from a main file, alongside rays :
//
//	package main
//
//	import (
//	  "github.com/BeamFoundry/rays"
//	  _ "github.com/BeamFoundry/rays-orm"
//	)
//
// Importing this package registers the default [github.com/BeamFoundry/rays-orm/pkg/core.GormTransactional]
// auto-configuration and wires GORM's default logger (gorm.io/gorm/logger.Default) to Rays's live
// package logger under the "gorm.io/gorm" key (level via rays.logging.loggers, behavior via rays.gorm.logging).
//
// # Packages
//
// This project divides its code between the following packages :
//
//   - [github.com/BeamFoundry/rays-orm/pkg/core]: Contains all the repository interfaces and objects.
//   - [github.com/BeamFoundry/rays-orm/pkg/tx]: Contains the GORM transaction provider implementation.
//   - [github.com/BeamFoundry/rays-orm/pkg/util]: Contains query helpers and OrmQueryFunc utilities.
package rays_orm //nolint:revive // Ignoring package naming hint

import (
	_ "github.com/BeamFoundry/rays-orm/internal/autoconfig" // autoconfig
)
