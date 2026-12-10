package core

import (
	"errors"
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
	db.Dialector = sqlServerStubDialector{Dialector: db.Dialector}
	stmt := &gorm.Statement{DB: db, ConnPool: db.ConnPool, Table: "parents", Schema: qb.schema}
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

	// 3. hasReorderClause non-OrderBy branch + tableAliasBuilder passthrough.
	if hasReorderClause(clause.Expr{SQL: "x"}) {
		t.Fatal("expected false for non-OrderBy expression")
	}
	tab := &tableAliasBuilder{Builder: stmtDirect, tableAlias: "a"}
	tab.WriteQuoted(clause.Table{Name: "parents"})

	// 4. schemaQueryClauseExprs non-WHERE and non-clause.Where guards.
	sNoWhere := &schema.Schema{QueryClauses: []clause.Interface{nonWhereQueryClause{}}}
	if exprs := schemaQueryClauseExprs(db, sNoWhere, "a"); exprs != nil {
		t.Fatalf("expected nil for non-WHERE clause, got %v", exprs)
	}
	sBadWhere := &schema.Schema{QueryClauses: []clause.Interface{badWhereExprClause{}}}
	if exprs := schemaQueryClauseExprs(db, sBadWhere, "a"); exprs != nil {
		t.Fatalf("expected nil for non-clause.Where expression, got %v", exprs)
	}
}
