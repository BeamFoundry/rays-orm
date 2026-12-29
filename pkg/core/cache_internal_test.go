package core

import (
	"reflect"
	"testing"

	"gorm.io/gorm/schema"
)

func TestBuildIDExtractor(t *testing.T) {
	t.Run("nil schema returns nil", func(t *testing.T) {
		if ext := buildIDExtractor[struct{ ID uint }, uint](nil); ext != nil {
			t.Fatal("expected nil extractor for nil schema")
		}
	})

	t.Run("composite primary key returns nil", func(t *testing.T) {
		type compositeModel struct {
			TenantID uint `gorm:"primaryKey"`
			ItemID   uint `gorm:"primaryKey"`
		}
		qb := gormQueryBuilder[compositeModel, uint]{}.New(nil)
		if ext := buildIDExtractor[compositeModel, uint](qb.schema); ext != nil {
			t.Fatal("expected nil extractor for composite primary key")
		}
	})

	t.Run("extracts scalar, pointer, zero, nil, and mismatched PKs", func(t *testing.T) {
		type scalarModel struct {
			ID uint `gorm:"primaryKey"`
		}
		qbScalar := gormQueryBuilder[scalarModel, uint]{}.New(nil)
		extScalar := buildIDExtractor[scalarModel, uint](qbScalar.schema)
		if extScalar == nil {
			t.Fatal("expected non-nil extractor")
		}
		if _, ok := extScalar(nil); ok {
			t.Fatal("expected false for nil entity")
		}
		if _, ok := extScalar(&scalarModel{ID: 0}); ok {
			t.Fatal("expected false for zero PK")
		}
		if id, ok := extScalar(&scalarModel{ID: 42}); !ok || id != 42 {
			t.Fatalf("expected (42, true), got (%d, %v)", id, ok)
		}

		// Mismatched K type (string vs uint PK) returns false.
		extMismatch := buildIDExtractor[scalarModel, string](qbScalar.schema)
		if _, ok := extMismatch(&scalarModel{ID: 7}); ok {
			t.Fatal("expected false for mismatched PK type")
		}

		// Pointer PK field unwrapped to value K.
		type ptrPKModel struct {
			ID *uint `gorm:"primaryKey"`
		}
		qbPtr := gormQueryBuilder[ptrPKModel, uint]{}.New(nil)
		extPtr := buildIDExtractor[ptrPKModel, uint](qbPtr.schema)
		if extPtr == nil {
			t.Fatal("expected non-nil extractor for pointer PK")
		}
		if _, ok := extPtr(&ptrPKModel{ID: nil}); ok {
			t.Fatal("expected false for nil pointer PK")
		}
		v := uint(99)
		if id, ok := extPtr(&ptrPKModel{ID: &v}); !ok || id != 99 {
			t.Fatalf("expected (99, true), got (%d, %v)", id, ok)
		}
	})
}

func TestBuildStandaloneEvictFn(t *testing.T) {
	fnVoid, err := buildStandaloneEvictFn(reflect.TypeFor[func(string)]())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if outs := fnVoid(nil); outs != nil {
		t.Fatalf("expected nil outs for void func, got %v", outs)
	}

	fnErr, err := buildStandaloneEvictFn(reflect.TypeFor[func(string) error]())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	outs := fnErr(nil)
	if len(outs) != 1 || !outs[0].IsNil() {
		t.Fatalf("expected single nil error return, got %v", outs)
	}

	if _, err := buildStandaloneEvictFn(reflect.TypeFor[func() int]()); err == nil {
		t.Fatal("expected error for non-error return type")
	}
	if _, err := buildStandaloneEvictFn(reflect.TypeFor[func() (int, error)]()); err == nil {
		t.Fatal("expected error for multi-return signature")
	}
}

func TestOrmRepositoryCurrentContextFallback(t *testing.T) {
	var r OrmRepository[struct{ ID uint }, uint]
	if ctx := r.currentContext(); ctx == nil {
		t.Fatal("expected non-nil background context when txManager is nil")
	}

	// Ensure no-PK schema returns nil extractor too.
	noPK := &schema.Schema{}
	if ext := buildIDExtractor[struct{ Name string }, uint](noPK); ext != nil {
		t.Fatal("expected nil extractor for schema without primary keys")
	}
}
