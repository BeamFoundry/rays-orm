package core

import (
	"context"
	"reflect"

	"github.com/BeamFoundry/rays-cache/pkg/repo"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	. "github.com/BeamFoundry/rays/pkg/lang"
)

var (
	errorInterfaceType = reflect.TypeFor[error]()
	gormDBType         = reflect.TypeFor[*gorm.DB]()
)

type baseError = Error

type dbLoadError struct {
	baseError
}

func buildIDExtractor[T any, ID comparable](s *schema.Schema) repo.IDExtractor[T, ID] {
	if s == nil || len(s.PrimaryFields) != 1 {
		return nil
	}
	pkField := s.PrimaryFields[0]
	return func(entity *T) (ID, bool) {
		var zero ID
		if entity == nil {
			return zero, false
		}
		val, isZero := pkField.ValueOf(context.Background(), reflect.ValueOf(entity))
		if isZero {
			return zero, false
		}
		if id, ok := val.(ID); ok {
			return id, true
		}
		rv := reflect.ValueOf(val)
		if rv.Kind() == reflect.Pointer {
			rv = rv.Elem()
		}
		if id, ok := rv.Interface().(ID); ok {
			return id, true
		}
		return zero, false
	}
}

func isEvictMode(mode repo.FieldCacheMode) bool {
	return mode == repo.FieldCacheEvict || mode == repo.FieldCacheEvictAll
}

func buildStandaloneEvictFn(ft reflect.Type) (func([]reflect.Value) []reflect.Value, Error) {
	numOut := ft.NumOut()
	if numOut > 1 || (numOut == 1 && !ft.Out(0).Implements(errorInterfaceType)) {
		return nil, NewError(
			illegalArgumentError,
			"Standalone CacheEvict function must return nothing or an error",
			"signature", ft.String(),
		)
	}
	return func([]reflect.Value) []reflect.Value {
		if numOut == 0 {
			return nil
		}
		return []reflect.Value{reflect.Zero(ft.Out(0))}
	}, nil
}
