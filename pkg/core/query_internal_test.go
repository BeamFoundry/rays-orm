package core

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

type failingClauseBuilder struct {
	err error
}

func (f *failingClauseBuilder) WriteByte(byte) error {
	return errors.New("write byte failed")
}

func (f *failingClauseBuilder) WriteString(string) (int, error) {
	return 0, errors.New("write string failed")
}

func (f *failingClauseBuilder) WriteQuoted(any) {}

func (f *failingClauseBuilder) AddVar(clause.Writer, ...any) {}

func (f *failingClauseBuilder) AddError(err error) error {
	f.err = err
	return err
}

func TestWriteHelpersRecordErrors(t *testing.T) {
	b := &failingClauseBuilder{}
	writeSQL(b, "SELECT 1")
	if b.err == nil {
		t.Fatal("expected writeSQL to record error on builder")
	}

	b = &failingClauseBuilder{}
	writeByte(b, ')')
	if b.err == nil {
		t.Fatal("expected writeByte to record error on builder")
	}
}

func TestQueryBuilderDefaultNamerFallback(t *testing.T) {
	type sample struct {
		ID uint
	}
	qb := gormQueryBuilder[sample, uint]{}.New(nil)
	if qb.schema == nil || qb.schemaErr != nil {
		t.Fatalf("expected valid schema with nil namer, got err=%v", qb.schemaErr)
	}
	qb.schema.Relationships.Relations["Synthetic"] = &schema.Relationship{Name: "Synthetic"}
	cands := qb.candidatesFor(qb.schema)
	if len(cands) != 1 || cands[0].name != "ID" {
		t.Fatalf("expected only ID candidate, got %v", cands)
	}

	type nonStructSliceSample struct {
		Meta []string
		ID   uint
	}
	qbSlice := gormQueryBuilder[nonStructSliceSample, uint]{}.New(nil)
	if candsSlice := qbSlice.candidatesFor(qbSlice.schema); len(candsSlice) != 1 || candsSlice[0].name != "ID" {
		t.Fatalf("expected non-struct slice field to be skipped, got %v", candsSlice)
	}

	// Verify resolveLiveField and resolveLiveRelation fallback paths.
	origField := &schema.Field{Name: "Missing", BindNames: []string{"Missing"}}
	if got := resolveLiveField(nil, origField); got != origField {
		t.Fatal("expected fallback field for nil schema")
	}
	if got := resolveLiveField(qb.schema, origField); got != origField {
		t.Fatal("expected fallback field when missing from schema")
	}

	origRel := &schema.Relationship{Name: "MissingRel"}
	step := relationStep{rel: origRel, relName: "MissingRel", embeddedBindNames: []string{"Embed", "MissingRel"}}
	if got := resolveLiveRelation(nil, step); got != origRel {
		t.Fatal("expected fallback relation for nil schema")
	}
	if got := resolveLiveRelation(qb.schema, step); got != origRel {
		t.Fatal("expected fallback relation when embedded container is missing")
	}
	directStep := relationStep{rel: origRel, relName: "MissingRel"}
	if got := resolveLiveRelation(qb.schema, directStep); got != origRel {
		t.Fatal("expected fallback relation when direct relation is missing")
	}
}

type sqlServerStubDialector struct {
	gorm.Dialector
}

func (sqlServerStubDialector) Name() string {
	return sqlServerDialectorName
}

type nonWhereQueryClause struct{}

func (nonWhereQueryClause) Name() string               { return "CUSTOM" }
func (nonWhereQueryClause) Build(clause.Builder)       {}
func (nonWhereQueryClause) MergeClause(*clause.Clause) {}

type badWhereExprClause struct{}

func (badWhereExprClause) Name() string         { return "WHERE" }
func (badWhereExprClause) Build(clause.Builder) {}
func (badWhereExprClause) MergeClause(c *clause.Clause) {
	c.Expression = clause.Expr{SQL: "1=1"}
}

func TestInternalEdgeCases(t *testing.T) {
	// 1. effectiveParentTable nil statement & SQL Server TOP 1 relation ordering subquery.
	if got := effectiveParentTable(nil); got != clause.CurrentTable {
		t.Fatalf("expected CurrentTable for nil stmt, got %q", got)
	}

	type child struct {
		Name     string
		ID       uint
		ParentID uint
	}
	type parent struct {
		Name  string
		Child child
		ID    uint
	}
	qb := gormQueryBuilder[parent, uint]{}.New(nil)
	db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{DryRun: true})
	if err != nil {
		t.Fatalf("unexpected gorm open err: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("unexpected sql.DB err: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := sqlDB.Close(); closeErr != nil {
			t.Errorf("failed closing sqlite pool: %v", closeErr)
		}
	})
	db.Dialector = sqlServerStubDialector{Dialector: db.Dialector}
	stmt := &gorm.Statement{DB: db, ConnPool: db.ConnPool, Context: context.Background(), Table: "parents", Schema: qb.schema}
	rel := qb.schema.Relationships.Relations["Child"]
	childNameField := rel.FieldSchema.FieldsByName["Name"]
	order := &orderByQuery{
		field:     childNameField,
		relations: []relationStep{newRelationStep(rel)},
		order:     orderSortings.DESC,
	}
	ctx := newQueryBuildCtx("_ord_", stmt)
	buildOrderItem(stmt, order, ctx)
	sql := stmt.SQL.String()
	if !strings.Contains(sql, "(SELECT TOP 1 ") || strings.Contains(sql, "LIMIT 1") {
		t.Fatalf("expected SQL Server TOP 1 syntax, got %q", sql)
	}

	// 2. compositeOrderExpr direct column branch (both ASC and DESC).
	stmtDirect := &gorm.Statement{DB: db, ConnPool: db.ConnPool, Table: "parents", Schema: qb.schema}
	comp := &compositeOrderExpr{
		parsed: []*orderByQuery{
			{field: qb.schema.FieldsByName["Name"], order: orderSortings.DESC},
		},
	}
	comp.Build(stmtDirect)
	if !strings.Contains(stmtDirect.SQL.String(), "DESC") {
		t.Fatalf("expected DESC in direct compositeOrderExpr, got %q", stmtDirect.SQL.String())
	}

	// 3. extractReorderedClause non-OrderBy branch + tableAliasBuilder WriteQuoted & AddVar rewrites.
	if _, ok := extractReorderedClause(clause.Expr{SQL: "x"}); ok {
		t.Fatal("expected false for non-OrderBy expression")
	}
	tab := &tableAliasBuilder{Builder: stmtDirect, tableAlias: "a"}
	tab.WriteQuoted(clause.Table{Name: clause.CurrentTable})
	tab.WriteQuoted(clause.Table{Name: "parents"})
	tab.AddVar(stmtDirect,
		clause.Column{Table: clause.CurrentTable, Name: "col_b"},
		clause.Table{Name: clause.CurrentTable},
		clause.Where{Exprs: []clause.Expression{clause.Eq{Column: clause.Column{Table: clause.CurrentTable, Name: "col_c"}, Value: 7}}},
		clause.Eq{Column: clause.Column{Table: clause.CurrentTable, Name: "x"}, Value: 1},
		"plain_val",
	)
	if !strings.Contains(stmtDirect.SQL.String(), "`a`.`col_b`") {
		t.Fatalf("expected rewritten CurrentTable column in AddVar, got %q", stmtDirect.SQL.String())
	}
	if !strings.Contains(stmtDirect.SQL.String(), "WHERE `a`.`col_c` =") {
		t.Fatalf("expected clause.Interface dispatch preserving WHERE prefix, got %q", stmtDirect.SQL.String())
	}
	ac := &aliasedClause{
		iface:      clause.Where{Exprs: []clause.Expression{clause.Eq{Column: clause.Column{Table: clause.CurrentTable, Name: "y"}, Value: 2}}},
		tableAlias: "a",
	}
	ac.Build(stmtDirect)

	// 4. syncParentTableAlias nil stmt, empty Table with existing Schema, TableExpr with/without alias, and explicit table without alias.
	if _, a := syncParentTableAlias(nil); a != "" {
		t.Fatalf("expected empty alias for nil stmt, got %q", a)
	}
	p := parent{}
	syncDB := db.Session(&gorm.Session{NewDB: true}).Model(&p).
		Clauses(clause.From{Tables: []clause.Table{{Name: clause.CurrentTable, Alias: "u"}}})
	syncDB.Statement.Schema = qb.schema
	syncDB.Statement.Table = ""
	if _, alias := syncParentTableAlias(syncDB.Statement); alias != "u" {
		t.Fatalf("expected Table to be alias 'u', got %q", alias)
	}
	fromClause := syncDB.Statement.Clauses["FROM"].Expression.(clause.From)
	if fromClause.Tables[0].Name != "parents" {
		t.Fatalf("expected FROM source table 'parents' to be preserved, got %q", fromClause.Tables[0].Name)
	}

	syncNoAliasExpr := db.Session(&gorm.Session{NewDB: true}).Model(&p).Table("parents")
	syncParentTableAlias(syncNoAliasExpr.Statement)
	if syncNoAliasExpr.Statement.Table != "parents" {
		t.Fatalf("expected Table 'parents', got %q", syncNoAliasExpr.Statement.Table)
	}

	syncExplicit := db.Session(&gorm.Session{NewDB: true}).Model(&p).
		Clauses(clause.From{Tables: []clause.Table{{Name: "parents_archive"}}})
	syncParentTableAlias(syncExplicit.Statement)
	if syncExplicit.Statement.Table != "parents_archive" {
		t.Fatalf("expected Table 'parents_archive', got %q", syncExplicit.Statement.Table)
	}

	// 5. rewritePrimaryKeyWhereAlias guards (nil schema, missing WHERE, zero PK, non-Eq/mismatched trailing expr).
	rewritePrimaryKeyWhereAlias(&gorm.Statement{}, "parents", "u")
	pVal := reflect.ValueOf(parent{ID: 42})
	rewritePrimaryKeyWhereAlias(&gorm.Statement{Schema: qb.schema, ReflectValue: pVal, Clauses: map[string]clause.Clause{}}, "parents", "u")
	rewritePrimaryKeyWhereAlias(&gorm.Statement{
		Schema:       qb.schema,
		ReflectValue: reflect.ValueOf(parent{}),
		Clauses:      map[string]clause.Clause{"WHERE": {Expression: clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "1=1"}}}}},
	}, "parents", "u")
	rewritePrimaryKeyWhereAlias(&gorm.Statement{
		Schema:       qb.schema,
		ReflectValue: pVal,
		Clauses:      map[string]clause.Clause{"WHERE": {Expression: clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "1=1"}}}}},
	}, "parents", "u")
	rewritePrimaryKeyWhereAlias(&gorm.Statement{
		Schema:       qb.schema,
		ReflectValue: pVal,
		Clauses: map[string]clause.Clause{"WHERE": {Expression: clause.Where{Exprs: []clause.Expression{
			clause.Eq{Column: clause.Column{Table: "other", Name: "id"}, Value: uint(42)},
		}}}},
	}, "parents", "u")

	// 6. schemaQueryClauseExprs non-WHERE and non-clause.Where guards.
	sNoWhere := &schema.Schema{QueryClauses: []clause.Interface{nonWhereQueryClause{}}}
	if exprs := schemaQueryClauseExprs(context.Background(), db, sNoWhere, "a"); exprs != nil {
		t.Fatalf("expected nil for non-WHERE clause, got %v", exprs)
	}
	sBadWhere := &schema.Schema{QueryClauses: []clause.Interface{badWhereExprClause{}}}
	if exprs := schemaQueryClauseExprs(context.Background(), db, sBadWhere, "a"); exprs != nil {
		t.Fatalf("expected nil for non-clause.Where expression, got %v", exprs)
	}
}
