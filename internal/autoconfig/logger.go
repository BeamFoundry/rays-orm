package autoconfig

import (
	"context"
	"embed"
	"sync/atomic"
	"time"

	"github.com/BeamFoundry/rays"
	sloggorm "github.com/orandin/slog-gorm"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	. "github.com/BeamFoundry/rays/pkg/core"
	. "github.com/BeamFoundry/rays/pkg/lang"
)

const (
	gormLoggerPackage    = "gorm.io/gorm"
	defaultSlowThreshold = 200 * time.Millisecond
)

type gormLoggerState struct {
	delegate             gormlogger.Interface
	parameterizedQueries bool
}

type gormLoggerStore struct {
	state atomic.Pointer[gormLoggerState]
}

type gormSlogLogger struct {
	store *gormLoggerStore
	mode  gormlogger.LogLevel
}

// GormLoggingProperties configures GORM's default logger under the "rays.gorm.logging" key.
type GormLoggingProperties struct {
	ConfigurationProperties `Name:"rays.gorm.logging"`

	slowThreshold             time.Duration
	ignoreRecordNotFoundError bool
	parameterizedQueries      bool
	traceAll                  bool
}

//go:embed config
var defaultConfigFS embed.FS

var (
	defaultGormLogger gormLoggerStore

	_    gormlogger.Interface = gormSlogLogger{}
	_    gorm.ParamsFilter    = gormSlogLogger{}
	_, _                      = any(&GormLoggingProperties{}).(Stereotype)
)

func init() {
	//nolint:errcheck // Default embedded YAML configuration cannot fail to register
	rays.ApplicationContext().AddDefaultConfigFS(defaultConfigFS)

	defaultGormLogger.state.Store(newGormLoggerState(&GormLoggingProperties{
		slowThreshold:             defaultSlowThreshold,
		ignoreRecordNotFoundError: true,
		parameterizedQueries:      true,
		traceAll:                  false,
	}))

	gormlogger.Default = gormSlogLogger{store: &defaultGormLogger}
}

func newGormLoggerState(props *GormLoggingProperties) *gormLoggerState {
	opts := []sloggorm.Option{
		sloggorm.WithHandler(
			rays.ApplicationContext().LoggerForPackage(gormLoggerPackage).Handler(),
		),
	}
	if props.slowThreshold > 0 {
		opts = append(opts, sloggorm.WithSlowThreshold(props.slowThreshold))
	}
	if !props.ignoreRecordNotFoundError {
		opts = append(opts, sloggorm.WithRecordNotFoundError())
	}
	if props.traceAll {
		opts = append(opts, sloggorm.WithTraceAll())
	}
	return &gormLoggerState{
		delegate:             sloggorm.New(opts...),
		parameterizedQueries: props.parameterizedQueries,
	}
}

// PostConstruct applies the configured "rays.gorm.logging" properties to GORM's default logger.
func (this *GormLoggingProperties) PostConstruct() Error {
	defaultGormLogger.state.Store(newGormLoggerState(this))
	return nil
}

func (this gormSlogLogger) delegate() gormlogger.Interface {
	d := this.store.state.Load().delegate
	if this.mode == gormlogger.Info {
		return d.LogMode(gormlogger.Info)
	}
	return d
}

// LogMode returns a copy of the logger with the requested GORM log mode applied.
func (this gormSlogLogger) LogMode(level gormlogger.LogLevel) gormlogger.Interface {
	this.mode = level
	return this
}

// Info forwards informational messages unless the session logger is silenced.
func (this gormSlogLogger) Info(ctx context.Context, msg string, data ...any) {
	if this.mode == gormlogger.Silent {
		return
	}
	this.delegate().Info(ctx, msg, data...)
}

// Warn forwards warning messages unless the session logger is silenced.
func (this gormSlogLogger) Warn(ctx context.Context, msg string, data ...any) {
	if this.mode == gormlogger.Silent {
		return
	}
	this.delegate().Warn(ctx, msg, data...)
}

// Error forwards error messages unless the session logger is silenced.
func (this gormSlogLogger) Error(ctx context.Context, msg string, data ...any) {
	if this.mode == gormlogger.Silent {
		return
	}
	this.delegate().Error(ctx, msg, data...)
}

// Trace forwards SQL trace events unless the session logger is silenced.
func (this gormSlogLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	if this.mode == gormlogger.Silent {
		return
	}
	this.delegate().Trace(ctx, begin, fc, err)
}

// ParamsFilter redacts bound SQL parameters when parameterizedQueries is enabled.
func (this gormSlogLogger) ParamsFilter(_ context.Context, sql string, params ...any) (filteredSQL string, filteredParams []any) {
	if this.store.state.Load().parameterizedQueries {
		return sql, nil
	}
	return sql, params
}
