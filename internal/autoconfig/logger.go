package autoconfig

import (
	"context"
	"embed"
	"errors"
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
	delegate                  gormlogger.Interface
	slowThreshold             time.Duration
	ignoreRecordNotFoundError bool
	parameterizedQueries      bool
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
	_    BeamPreDestroy       = &GormLoggingProperties{}
	_, _                      = any(&GormLoggingProperties{}).(Stereotype)
)

func init() {
	//nolint:errcheck // Default embedded YAML configuration cannot fail to register
	rays.ApplicationContext().AddDefaultConfigFS(defaultConfigFS)

	defaultGormLogger.state.Store(defaultGormLoggerState())

	bridge := gormSlogLogger{store: &defaultGormLogger}
	gormlogger.Default = bridge
	gormlogger.Recorder.Interface = bridge.LogMode(gormlogger.Warn)
	gormlogger.RecorderParamsFilter = bridge.ParamsFilter
}

func defaultGormLoggerState() *gormLoggerState {
	return newGormLoggerState(&GormLoggingProperties{
		slowThreshold:             defaultSlowThreshold,
		ignoreRecordNotFoundError: true,
		parameterizedQueries:      true,
		traceAll:                  false,
	})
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
		delegate:                  sloggorm.New(opts...),
		slowThreshold:             props.slowThreshold,
		ignoreRecordNotFoundError: props.ignoreRecordNotFoundError,
		parameterizedQueries:      props.parameterizedQueries,
	}
}

func (this *gormLoggerState) isQualifyingError(err error) bool {
	return err != nil && (!this.ignoreRecordNotFoundError || !errors.Is(err, gorm.ErrRecordNotFound))
}

// PostConstruct applies the configured "rays.gorm.logging" properties to GORM's default logger.
func (this *GormLoggingProperties) PostConstruct() Error {
	defaultGormLogger.state.Store(newGormLoggerState(this))
	return nil
}

// PreDestroy restores GORM's default logger back to its secure baseline defaults on container teardown.
func (this *GormLoggingProperties) PreDestroy() Error {
	defaultGormLogger.state.Store(defaultGormLoggerState())
	return nil
}

func (this gormSlogLogger) allows(minLevel gormlogger.LogLevel) bool {
	return this.mode == 0 || this.mode >= minLevel
}

// LogMode returns a copy of the logger with the requested GORM log mode applied.
func (this gormSlogLogger) LogMode(level gormlogger.LogLevel) gormlogger.Interface {
	this.mode = level
	return this
}

// Info forwards informational messages unless capped below Info by LogMode.
func (this gormSlogLogger) Info(ctx context.Context, msg string, data ...any) {
	if !this.allows(gormlogger.Info) {
		return
	}
	this.store.state.Load().delegate.Info(ctx, msg, data...)
}

// Warn forwards warning messages unless capped below Warn by LogMode.
func (this gormSlogLogger) Warn(ctx context.Context, msg string, data ...any) {
	if !this.allows(gormlogger.Warn) {
		return
	}
	this.store.state.Load().delegate.Warn(ctx, msg, data...)
}

// Error forwards error messages unless capped below Error by LogMode.
func (this gormSlogLogger) Error(ctx context.Context, msg string, data ...any) {
	if !this.allows(gormlogger.Error) {
		return
	}
	this.store.state.Load().delegate.Error(ctx, msg, data...)
}

// Trace forwards SQL trace events while enforcing per-session LogMode ceilings before rendering SQL.
func (this gormSlogLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	st := this.store.state.Load()
	switch this.mode {
	case gormlogger.Silent:
		return
	case gormlogger.Error:
		if !st.isQualifyingError(err) {
			return
		}
	case gormlogger.Warn:
		if !st.isQualifyingError(err) && (st.slowThreshold <= 0 || time.Since(begin) <= st.slowThreshold) {
			return
		}
	case gormlogger.Info:
		st.delegate.LogMode(gormlogger.Info).Trace(ctx, begin, fc, err)
		return
	default:
	}
	st.delegate.Trace(ctx, begin, fc, err)
}

// ParamsFilter redacts bound SQL parameters when parameterizedQueries is enabled.
func (this gormSlogLogger) ParamsFilter(_ context.Context, sql string, params ...any) (filteredSQL string, filteredParams []any) {
	if this.store.state.Load().parameterizedQueries {
		return sql, nil
	}
	return sql, params
}
