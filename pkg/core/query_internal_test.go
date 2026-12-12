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

func (nonWhereQueryClause) Name() string         { return "HAVING" }
func (nonWhereQueryClause) Build(clause.Builder) {}
func (nonWhereQueryClause) MergeClause(c *clause.Clause) {
	c.Expression = clause.Expr{SQL: "COUNT(*) > 0"}
}

type markerOnlyClause struct{}

func (markerOnlyClause) Name() string               { return "marker_only" }
func (markerOnlyClause) Build(clause.Builder)       {}
func (markerOnlyClause) MergeClause(*clause.Clause) {}

type rawWhereExprClause struct{}

func (rawWhereExprClause) Name() string         { return "WHERE" }
func (rawWhereExprClause) Build(clause.Builder) {}
func (rawWhereExprClause) MergeClause(c *clause.Clause) {
	c.Expression = clause.Expr{SQL: "1=1"}
}

type rawWhereCommentClause struct{}

func (rawWhereCommentClause) Name() string         { return "WHERE" }
func (rawWhereCommentClause) Build(clause.Builder) {}
func (rawWhereCommentClause) MergeClause(c *clause.Clause) {
	c.Expression = clause.Expr{SQL: "1=1 OR 2=2 -- trailing"}
}

type decoratedWhereClause struct{}

func (decoratedWhereClause) Name() string         { return "WHERE" }
func (decoratedWhereClause) Build(clause.Builder) {}
func (decoratedWhereClause) MergeClause(c *clause.Clause) {
	c.Expression = clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "1=1"}}}
	c.AfterExpression = clause.Expr{SQL: "/* trailing */"}
}

type unsupportedWhereClause struct{}

func (unsupportedWhereClause) Name() string         { return "WHERE" }
func (unsupportedWhereClause) Build(clause.Builder) {}
func (unsupportedWhereClause) MergeClause(c *clause.Clause) {
	c.Expression = clause.OrderBy{}
}

func TestInternalEdgeCases(t *testing.T) {
	// 1. effectiveParentTable nil statement & SQL Server TOP 1 relation ordering subquery.
	if got := effectiveParentTable(nil); got != clause.CurrentTable {
		t.Fatalf("expected CurrentTable for nil stmt, got %q", got)
	}

	type leaf struct {
		Label   string
		ID      uint
		ChildID uint
	}
	type child struct {
		Name     string
		Leaf     leaf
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

	// 2. compositeOrderExpr direct column branch (both DESC and fallback PK when rootSchema is nil).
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
	stmtNoSchema := &gorm.Statement{DB: db, ConnPool: db.ConnPool, Table: "parents"}
	(&compositeOrderExpr{appendPK: true}).Build(stmtNoSchema)

	// 3. extractReorderedClause non-OrderBy branch + tableAliasBuilder WriteQuoted & AddVar rewrites (including PrimaryColumn without PK).
	if _, ok := extractReorderedClause(clause.Expr{SQL: "x"}); ok {
		t.Fatal("expected false for non-OrderBy expression")
	}
	noPKSchema := &schema.Schema{DBNames: []string{"first_col"}}
	tabNoPK := &tableAliasBuilder{Builder: stmtDirect, childSchema: noPKSchema, tableAlias: "a"}
	tabNoPK.WriteQuoted(clause.PrimaryColumn)
	if !strings.Contains(stmtDirect.SQL.String(), "`a`.`first_col`") {
		t.Fatalf("expected PrimaryColumn fallback to first DBName, got %q", stmtDirect.SQL.String())
	}
	tab := &tableAliasBuilder{Builder: stmtDirect, childSchema: rel.FieldSchema, tableAlias: "a"}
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
		iface:       clause.Where{Exprs: []clause.Expression{clause.Eq{Column: clause.Column{Table: clause.CurrentTable, Name: "y"}, Value: 2}}},
		childSchema: rel.FieldSchema,
		tableAlias:  "a",
	}
	ac.Build(stmtDirect)

	// 4. syncParentTableAlias, expectedGormParentSelectDBNames, expectedGormJoinSelectCols & gormGeneratedParentSelectCount edge cases.
	if _, a := syncParentTableAlias(nil); a != "" {
		t.Fatalf("expected empty alias for nil stmt, got %q", a)
	}
	if _, ok := expectedGormParentSelectDBNames(&gorm.Statement{Selects: []string{"name"}}); ok {
		t.Fatal("expected false when Selects is non-empty")
	}
	if _, ok := expectedGormParentSelectDBNames(&gorm.Statement{Schema: qb.schema}); ok {
		t.Fatal("expected false when no QueryFields, Omits, or Joins")
	}
	if names, ok := expectedGormParentSelectDBNames(&gorm.Statement{
		Schema:  qb.schema,
		Clauses: map[string]clause.Clause{"FROM": {Expression: clause.From{Joins: []clause.Join{{Table: clause.Table{Name: "other"}}}}}},
	}); !ok || len(names) == 0 {
		t.Fatalf("expected DBNames when FROM has Joins, got %v ok=%v", names, ok)
	}
	p := parent{}
	if _, ok := gormGeneratedParentSelectCount(
		&gorm.Statement{
			DB:           db.Session(&gorm.Session{QueryFields: true}),
			Schema:       qb.schema,
			Dest:         &p,
			ReflectValue: reflect.ValueOf(&p).Elem(),
		},
		clause.Select{Columns: []clause.Column{{Table: "other", Name: "id"}, {Table: "other", Name: "name"}}},
		"parents",
	); ok {
		t.Fatal("expected false when select column table mismatches prevTable")
	}

	// Verify nested join metadata, custom join alias, raw/unknown joins, and association column mismatch checks.
	joinDB := db.Session(&gorm.Session{NewDB: true}).Model(&p).
		Joins("Child").
		Joins("Child.Leaf").
		Joins("CROSS JOIN extra").
		Joins("Unknown.Relation")
	joinDB.Statement.Schema = qb.schema
	joinDB.Statement.Joins[1].Alias = "custom_leaf"
	expectedAssoc := []clause.Column{
		{Table: "Child", Name: "name", Alias: "Child__name"},
		{Table: "Child", Name: "id", Alias: "Child__id"},
		{Table: "Child", Name: "parent_id", Alias: "Child__parent_id"},
		{Table: "custom_leaf", Name: "label", Alias: "custom_leaf__label"},
		{Table: "custom_leaf", Name: "id", Alias: "custom_leaf__id"},
		{Table: "custom_leaf", Name: "child_id", Alias: "custom_leaf__child_id"},
	}
	assocCols := expectedGormJoinSelectCols(joinDB.Statement)
	if !reflect.DeepEqual(assocCols, expectedAssoc) {
		t.Fatalf("expected association columns %+v, got %+v", expectedAssoc, assocCols)
	}
	parentCols := make([]clause.Column, 0, len(qb.schema.DBNames))
	for _, dbName := range qb.schema.DBNames {
		parentCols = append(parentCols, clause.Column{Table: "parents", Name: dbName})
	}
	goodAssocSel := clause.Select{Columns: append(append([]clause.Column(nil), parentCols...), expectedAssoc...)}
	if count, ok := gormGeneratedParentSelectCount(joinDB.Statement, goodAssocSel, "parents"); !ok || count != len(parentCols) {
		t.Fatalf("expected unmodified Child + custom_leaf projection to pass with count=%d, got count=%d ok=%v", len(parentCols), count, ok)
	}
	childOnlySel := clause.Select{Columns: append(append([]clause.Column(nil), parentCols...), expectedAssoc[:3]...)}
	if _, ok := gormGeneratedParentSelectCount(joinDB.Statement, childOnlySel, "parents"); ok {
		t.Fatal("expected Child-only projection to fail when Child.Leaf is also joined")
	}
	tamperedSel := clause.Select{Columns: append([]clause.Column(nil), goodAssocSel.Columns...)}
	tamperedSel.Columns[len(tamperedSel.Columns)-1].Alias = "tampered"
	if _, ok := gormGeneratedParentSelectCount(joinDB.Statement, tamperedSel, "parents"); ok {
		t.Fatal("expected false when association column alias mismatches expected join metadata")
	}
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

	// 6. extractChildQueryClauses: unsupported clause error (both child and Many2Many join table) + marker-only + raw WHERE Expr + unsupported WHERE type.
	sUnsupported := &schema.Schema{QueryClauses: []clause.Interface{nonWhereQueryClause{}}}
	if _, clauseErr := extractChildQueryClauses(context.Background(), db, sUnsupported, "a"); clauseErr == nil {
		t.Fatal("expected error for unsupported HAVING clause")
	}
	sMarker := &schema.Schema{QueryClauses: []clause.Interface{markerOnlyClause{}}}
	if res, clauseErr := extractChildQueryClauses(context.Background(), db, sMarker, "a"); clauseErr != nil || len(res.where) != 0 || len(res.joins) != 0 {
		t.Fatalf("expected empty result for marker-only clause, got %+v err=%v", res, clauseErr)
	}
	sRawWhere := &schema.Schema{QueryClauses: []clause.Interface{rawWhereExprClause{}}}
	resRawWhere, clauseErr := extractChildQueryClauses(context.Background(), db, sRawWhere, "a")
	if clauseErr != nil || len(resRawWhere.where) != 1 {
		t.Fatalf("expected raw clause.Expr on WHERE to be preserved, got %+v err=%v", resRawWhere, clauseErr)
	}
	rawCheckStmt := &gorm.Statement{DB: db.Session(&gorm.Session{NewDB: true}), ConnPool: db.ConnPool}
	resRawWhere.where[0].Build(rawCheckStmt)
	if rawCheckStmt.SQL.String() != "(1=1)" {
		t.Fatalf("expected parenthesized raw WHERE expr '(1=1)', got %q", rawCheckStmt.SQL.String())
	}
	sRawComment := &schema.Schema{QueryClauses: []clause.Interface{rawWhereCommentClause{}}}
	resRawComment, clauseErr := extractChildQueryClauses(context.Background(), db, sRawComment, "a")
	if clauseErr != nil || len(resRawComment.where) != 1 {
		t.Fatalf("expected commented raw clause.Expr on WHERE to be preserved, got %+v err=%v", resRawComment, clauseErr)
	}
	rawCommentStmt := &gorm.Statement{DB: db.Session(&gorm.Session{NewDB: true}), ConnPool: db.ConnPool}
	resRawComment.where[0].Build(rawCommentStmt)
	if rawCommentStmt.SQL.String() != "(1=1 OR 2=2 -- trailing\n)" {
		t.Fatalf("expected newline before closing paren for commented WHERE expr, got %q", rawCommentStmt.SQL.String())
	}
	sDecoratedWhere := &schema.Schema{QueryClauses: []clause.Interface{decoratedWhereClause{}}}
	if _, err := extractChildQueryClauses(context.Background(), db, sDecoratedWhere, "a"); err == nil {
		t.Fatal("expected UnsupportedQueryClauseError for WHERE clause with AfterExpression decoration")
	}
	sUnsupportedWhere := &schema.Schema{QueryClauses: []clause.Interface{unsupportedWhereClause{}}}
	if _, err := extractChildQueryClauses(context.Background(), db, sUnsupportedWhere, "a"); err == nil {
		t.Fatal("expected UnsupportedQueryClauseError for non-Where/non-Expr WHERE clause")
	}

	// Verify requiredOrderHopColumns handles BelongsTo hops (OwnPrimaryKey == false) on both hop 0 and hop 1.
	btHop0 := &schema.Relationship{
		Name:        "Hop0",
		Type:        schema.BelongsTo,
		FieldSchema: &schema.Schema{PrimaryFields: []*schema.Field{{DBName: "id"}}},
		References: []*schema.Reference{{
			PrimaryKey:    &schema.Field{DBName: "id"},
			ForeignKey:    &schema.Field{DBName: "hop0_id"},
			OwnPrimaryKey: false,
		}},
	}
	btHop1 := &schema.Relationship{
		Name:        "Hop1",
		Type:        schema.BelongsTo,
		FieldSchema: &schema.Schema{PrimaryFields: []*schema.Field{{DBName: "id"}}},
		References: []*schema.Reference{{
			PrimaryKey:    &schema.Field{DBName: "id"},
			ForeignKey:    &schema.Field{DBName: "hop1_id"},
			OwnPrimaryKey: false,
		}},
	}
	gotBTCols := requiredOrderHopColumns([]*schema.Relationship{btHop0, btHop1}, 0, &schema.Field{DBName: "label"})
	if !reflect.DeepEqual(gotBTCols, []string{"id", "hop1_id"}) {
		t.Fatalf("expected BelongsTo hop 0 required columns [id hop1_id], got %v", gotBTCols)
	}

	// Verify existsExpr and buildOrderSubquery surface unsupported QueryClause errors via builder.AddError.
	errStmt := &gorm.Statement{DB: db.Session(&gorm.Session{NewDB: true}), ConnPool: db.ConnPool, Context: context.Background(), Table: "parents", Schema: qb.schema}
	badRel := &schema.Relationship{
		Name:        "BadChild",
		Type:        schema.HasOne,
		FieldSchema: sUnsupported,
		References:  rel.References,
	}
	(&existsExpr{rel: badRel, parentTable: "parents", alias: "_rel_1"}).Build(errStmt)
	if errStmt.Error == nil {
		t.Fatal("expected existsExpr to record unsupported child QueryClause error")
	}

	errJTStmt := &gorm.Statement{DB: db.Session(&gorm.Session{NewDB: true}), ConnPool: db.ConnPool, Context: context.Background(), Table: "parents", Schema: qb.schema}
	badM2MRel := &schema.Relationship{
		Name:        "BadM2M",
		Type:        schema.Many2Many,
		FieldSchema: rel.FieldSchema,
		JoinTable:   sUnsupported,
		References:  rel.References,
	}
	(&existsExpr{rel: badM2MRel, parentTable: "parents", alias: "_rel_1", joinAlias: "_rel_2"}).Build(errJTStmt)
	if errJTStmt.Error == nil {
		t.Fatal("expected existsExpr to record unsupported join-table QueryClause error")
	}

	errOrdStmt := &gorm.Statement{DB: db.Session(&gorm.Session{NewDB: true}), ConnPool: db.ConnPool, Context: context.Background(), Table: "parents", Schema: qb.schema}
	badOrd := &orderByQuery{
		field:     childNameField,
		relations: []relationStep{{rel: badRel, relName: "BadChild", pathKey: "BadChild"}},
		order:     orderSortings.ASC,
	}
	buildOrderSubquery(errOrdStmt, badOrd, newQueryBuildCtx("_ord_", errOrdStmt))
	if errOrdStmt.Error == nil {
		t.Fatal("expected buildOrderSubquery to record unsupported child QueryClause error")
	}

	// Verify existsExpr and buildOrderSubquery error when a placeholder relation lacks correlation metadata (References == nil).
	placeholderRel := &schema.Relationship{Name: "Unresolved", Type: schema.HasOne, FieldSchema: rel.FieldSchema}
	errUnresExists := &gorm.Statement{DB: db.Session(&gorm.Session{NewDB: true}), ConnPool: db.ConnPool, Context: context.Background(), Table: "parents", Schema: qb.schema}
	(&existsExpr{rel: placeholderRel, parentTable: "parents", alias: "_rel_1"}).Build(errUnresExists)
	if errUnresExists.Error == nil {
		t.Fatal("expected existsExpr to error when relation References are empty")
	}
	errUnresOrd := &gorm.Statement{DB: db.Session(&gorm.Session{NewDB: true}), ConnPool: db.ConnPool, Context: context.Background(), Table: "parents", Schema: qb.schema}
	unresOrd := &orderByQuery{
		field:     childNameField,
		relations: []relationStep{{rel: placeholderRel, relName: "Unresolved", pathKey: "Unresolved"}},
		order:     orderSortings.ASC,
	}
	buildOrderSubquery(errUnresOrd, unresOrd, newQueryBuildCtx("_ord_", errUnresOrd))
	if errUnresOrd.Error == nil {
		t.Fatal("expected buildOrderSubquery to error when relation References are empty")
	}
}
