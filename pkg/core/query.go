package core

import (
	"context"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
	"gorm.io/gorm/utils"

	. "github.com/BeamFoundry/rays/pkg/lang"
)

const (
	sqlServerDialectorName = "sqlserver"
	tableIdentPattern      = `(?:"[^"]+"|` + "`[^`]+`" + `|\[[^\]]+\]|\w+)`
)

var quotedTableAliasRegexp = regexp.MustCompile(
	`(?i)(?:.+?\s+AS\s+|^\s*` + tableIdentPattern + `(?:\.` + tableIdentPattern + `)*\s+)(?:"([^"]+)"|` + "`([^`]+)`" + `|\[([^\]]+)\]|(\w+))\s*$`,
)

type OrmQueryFunc = func(*gorm.DB) *gorm.DB

// Where Mode.
type whereModeEnum struct {
	AND,
	OR whereMode
}

type whereMode = Enum[whereModeEnum]

var whereModes whereModeEnum = whereMode{}.New()

// Where Operator.
type operatorEnum struct {
	IS, EQUALS, NOT,
	GREATERTHAN, AFTER,
	LESSTHAN, BEFORE,
	GREATERTHANOREQUAL, LESSTHANOREQUAL,
	ISNULL, NULL,
	ISNOTNULL, NOTNULL,
	BETWEEN,
	LIKE, IN,
	NOTLIKE, NOTIN operator
}

type operator = Enum[operatorEnum]

var operators operatorEnum = operator{}.New()

// Order sort.
type orderSortingEnum struct {
	ASC,
	DESC orderSorting
}

type orderSorting = Enum[orderSortingEnum]

var orderSortings orderSortingEnum = orderSorting{}.New()

type OrmQuery interface {
	Query(args ...any) OrmQueryFunc
}

type relationStep struct {
	rel               *schema.Relationship
	relName           string
	pathKey           string
	embeddedBindNames []string
}

func newRelationStep(rel *schema.Relationship) relationStep {
	pathKey := rel.Name
	if rel.Field != nil && len(rel.Field.EmbeddedBindNames) > 1 {
		pathKey = strings.Join(rel.Field.EmbeddedBindNames, ".")
	}
	var bindNames []string
	if rel.Field != nil {
		bindNames = rel.Field.EmbeddedBindNames
	}
	return relationStep{
		rel:               rel,
		relName:           rel.Name,
		pathKey:           pathKey,
		embeddedBindNames: bindNames,
	}
}

type whereQuery struct {
	field     *schema.Field
	relations []relationStep
	mode      whereMode
	operator  operator
}

func (this *whereQuery) NumArgs() int {
	switch this.operator {
	case operators.ISNULL, operators.ISNOTNULL, operators.NULL, operators.NOTNULL:
		return 0
	case operators.BETWEEN:
		return 2
	default:
		return 1
	}
}

// Operator translates the parsed operator enum into SQL.
//
//   - "IS", "EQUALS": "=" (default operator if none is specified)
//   - "NOT": "<>"
//   - "GREATERTHAN", "AFTER": ">"
//   - "LESSTHAN", "BEFORE": "<"
//   - "GREATERTHANOREQUAL": ">="
//   - "LESSTHANOREQUAL": "<="
//   - "ISNULL", "NULL": "IS NULL"
//   - "ISNOTNULL", "NOTNULL": "IS NOT NULL"
//   - "LIKE", "IN", "BETWEEN": translates to itself
//   - "NOTLIKE": "NOT LIKE"
//   - "NOTIN": "NOT IN"
func (this *whereQuery) Operator() string {
	switch this.operator {
	case operators.IS, operators.EQUALS:
		return "="
	case operators.NOT:
		return "<>"
	case operators.GREATERTHAN, operators.AFTER:
		return ">"
	case operators.GREATERTHANOREQUAL:
		return ">="
	case operators.LESSTHAN, operators.BEFORE:
		return "<"
	case operators.LESSTHANOREQUAL:
		return "<="
	case operators.ISNULL, operators.NULL:
		return "IS NULL"
	case operators.ISNOTNULL, operators.NOTNULL:
		return "IS NOT NULL"
	case operators.NOTLIKE:
		return "NOT LIKE"
	case operators.NOTIN:
		return "NOT IN"
	default:
		return this.operator.String()
	}
}

func (this *whereQuery) isNullCheck() bool {
	return this.operator == operators.ISNULL || this.operator == operators.NULL
}

func (this *whereQuery) columnExpr(tableAlias, dbName string, args ...any) clause.Expression {
	col := clause.Column{Table: tableAlias, Name: dbName}
	switch this.operator {
	case operators.NOT:
		return &binaryOpExpr{column: col, op: " <> ", value: args[0]}
	case operators.GREATERTHAN, operators.AFTER:
		return clause.Gt{Column: col, Value: args[0]}
	case operators.GREATERTHANOREQUAL:
		return clause.Gte{Column: col, Value: args[0]}
	case operators.LESSTHAN, operators.BEFORE:
		return clause.Lt{Column: col, Value: args[0]}
	case operators.LESSTHANOREQUAL:
		return clause.Lte{Column: col, Value: args[0]}
	case operators.ISNULL, operators.NULL:
		return clause.Eq{Column: col, Value: nil}
	case operators.ISNOTNULL, operators.NOTNULL:
		return clause.Neq{Column: col, Value: nil}
	case operators.LIKE:
		return clause.Like{Column: col, Value: args[0]}
	case operators.NOTLIKE:
		return clause.Not(clause.Like{Column: col, Value: args[0]})
	case operators.IN:
		return clause.IN{Column: col, Values: sliceToAny(args[0])}
	case operators.NOTIN:
		vals := sliceToAny(args[0])
		if len(vals) == 0 {
			return clause.Expr{SQL: "1 = 1"}
		}
		return clause.Not(clause.IN{Column: col, Values: vals})
	case operators.BETWEEN:
		return &betweenExpr{column: col, low: args[0], high: args[1]}
	default:
		return &binaryOpExpr{column: col, op: " = ", value: args[0]}
	}
}

type orderByQuery struct {
	field     *schema.Field
	relations []relationStep
	order     orderSorting
}

type boundCondition struct {
	cond *whereQuery
	args []any
}

type binaryOpExpr struct {
	value  any
	op     string
	column clause.Column
}

func (b *binaryOpExpr) Build(builder clause.Builder) {
	builder.WriteQuoted(b.column)
	writeSQL(builder, b.op)
	builder.AddVar(builder, b.value)
}

type betweenExpr struct {
	low    any
	high   any
	column clause.Column
}

func (b *betweenExpr) Build(builder clause.Builder) {
	builder.WriteQuoted(b.column)
	writeSQL(builder, " BETWEEN ")
	builder.AddVar(builder, b.low)
	writeSQL(builder, " AND ")
	builder.AddVar(builder, b.high)
}

func extractTableExprAlias(sql string) string {
	if m := quotedTableAliasRegexp.FindStringSubmatch(sql); len(m) == 5 {
		for _, g := range m[1:] {
			if g != "" {
				return g
			}
		}
	}
	return ""
}

// syncParentTableAlias resolves the final FROM alias right before GORM renders SELECT,
// FROM, WHERE, and ORDER BY. When clause.From references clause.CurrentTable with an alias
// and no TableExpr is present, it materializes the real source table name so updating
// Statement.Table to the alias never replaces the source with its own alias; when TableExpr
// is present, GORM's FROM builder renders TableExpr (and its bound Vars) verbatim, so
// clause.CurrentTable is left intact.
func syncParentTableAlias(stmt *gorm.Statement) (prevTable, alias string) {
	if stmt == nil {
		return "", ""
	}
	prevTable = stmt.Table
	sourceTable := prevTable
	if sourceTable == "" && stmt.Schema != nil {
		sourceTable = stmt.Schema.Table
	}

	if c, ok := stmt.Clauses["FROM"]; ok {
		if from, ok := c.Expression.(clause.From); ok && len(from.Tables) > 0 {
			if from.Tables[0].Alias != "" {
				if stmt.TableExpr == nil && (from.Tables[0].Name == "" || from.Tables[0].Name == clause.CurrentTable) {
					tables := make([]clause.Table, len(from.Tables))
					copy(tables, from.Tables)
					tables[0].Name = sourceTable
					from.Tables = tables
					c.Expression = from
					stmt.Clauses["FROM"] = c
				}
				stmt.Table = from.Tables[0].Alias
				return prevTable, from.Tables[0].Alias
			}
			if from.Tables[0].Name != "" && from.Tables[0].Name != clause.CurrentTable {
				stmt.Table = from.Tables[0].Name
				return prevTable, from.Tables[0].Name
			}
		}
	}

	if stmt.TableExpr != nil {
		if alias = extractTableExprAlias(stmt.TableExpr.SQL); alias != "" {
			stmt.Table = alias
			return prevTable, alias
		}
	}
	return prevTable, ""
}

func lookupRelationLocked(s *schema.Schema, name string) (*schema.Relationship, bool) {
	s.Relationships.Mux.RLock()
	rel, ok := s.Relationships.Relations[name]
	s.Relationships.Mux.RUnlock()
	return rel, ok
}

func resolveJoinRelations(root *schema.Schema, joinName string) []*schema.Relationship {
	if rel, ok := lookupRelationLocked(root, joinName); ok {
		return []*schema.Relationship{rel}
	}
	parts := strings.Split(joinName, ".")
	if len(parts) <= 1 {
		return nil
	}
	cur := root
	rels := make([]*schema.Relationship, 0, len(parts))
	for _, part := range parts {
		rel, ok := lookupRelationLocked(cur, part)
		if !ok {
			return nil
		}
		rels = append(rels, rel)
		cur = rel.FieldSchema
	}
	return rels
}

func expectedGormParentSelectDBNames(stmt *gorm.Statement) ([]string, bool) {
	if len(stmt.Selects) > 0 || stmt.Schema == nil {
		return nil, false
	}
	if len(stmt.Omits) > 0 {
		selectCols, _ := stmt.SelectAndOmitColumns(false, false)
		names := make([]string, 0, len(stmt.Schema.DBNames))
		for _, dbName := range stmt.Schema.DBNames {
			if v, ok := selectCols[dbName]; (ok && v) || !ok {
				names = append(names, dbName)
			}
		}
		return names, true
	}
	fromHasJoins := false
	if from, ok := stmt.Clauses["FROM"].Expression.(clause.From); ok && len(from.Joins) > 0 {
		fromHasJoins = true
	}
	if len(stmt.Joins) > 0 || fromHasJoins {
		return stmt.Schema.DBNames, true
	}
	if stmt.DB != nil && stmt.ReflectValue.IsValid() {
		queryFields := stmt.QueryFields
		if !queryFields {
			//nolint:revive,exhaustive // not needed
			switch stmt.ReflectValue.Kind() {
			case reflect.Struct:
				queryFields = stmt.ReflectValue.Type() != stmt.Schema.ModelType
			case reflect.Slice:
				queryFields = stmt.ReflectValue.Type().Elem() != stmt.Schema.ModelType
			}
		}
		if queryFields {
			destStmt := gorm.Statement{DB: stmt.DB}
			if err := destStmt.Parse(stmt.Dest); err == nil && (stmt.QueryFields || destStmt.Schema.ModelType != stmt.Schema.ModelType) {
				return destStmt.Schema.DBNames, true
			}
		}
	}
	return nil, false
}

func expectedGormJoinSelectCols(stmt *gorm.Statement) []clause.Column {
	if len(stmt.Joins) == 0 {
		return nil
	}
	var cols []clause.Column
	specified := make(map[string]struct{}, len(stmt.Joins))
	for i := range stmt.Joins {
		j := &stmt.Joins[i]
		rels := resolveJoinRelations(stmt.Schema, j.Name)
		parentAlias := ""
		for idx, rel := range rels {
			curAlias := rel.Name
			if parentAlias != "" {
				curAlias = utils.NestedRelationName(parentAlias, curAlias)
			}
			if _, seen := specified[curAlias]; !seen {
				tableAlias := curAlias
				if idx == len(rels)-1 && j.Alias != "" {
					tableAlias = j.Alias
				}
				colStmt := gorm.Statement{
					Table: tableAlias, DB: stmt.DB, Schema: rel.FieldSchema,
					Selects: j.Selects, Omits: j.Omits,
				}
				selectCols, restricted := colStmt.SelectAndOmitColumns(false, false)
				for _, dbName := range rel.FieldSchema.DBNames {
					if v, ok := selectCols[dbName]; (ok && v) || (!ok && !restricted) {
						cols = append(cols, clause.Column{
							Table: tableAlias,
							Name:  dbName,
							Alias: utils.NestedRelationName(tableAlias, dbName),
						})
					}
				}
				specified[curAlias] = struct{}{}
			}
			parentAlias = curAlias
		}
	}
	return cols
}

func gormGeneratedParentSelectCount(stmt *gorm.Statement, sel clause.Select, prevTable string) (int, bool) {
	parentNames, ok := expectedGormParentSelectDBNames(stmt)
	if !ok {
		return 0, false
	}
	assocCols := expectedGormJoinSelectCols(stmt)
	if len(sel.Columns) != len(parentNames)+len(assocCols) {
		return 0, false
	}
	for i, dbName := range parentNames {
		col := sel.Columns[i]
		if col.Table != prevTable || col.Name != dbName || col.Alias != "" || col.Raw {
			return 0, false
		}
	}
	for i, exp := range assocCols {
		col := sel.Columns[len(parentNames)+i]
		if col.Table != exp.Table || col.Name != exp.Name || col.Alias != exp.Alias || col.Raw {
			return 0, false
		}
	}
	return len(parentNames), true
}

// installSelectAliasSync clones the query's ClauseBuilders map on a per-query GORM session and
// wraps the SELECT builder so alias synchronization runs after all scope waves drain, even when
// a dialector or caller configured ClauseBuilders["SELECT"]. It preserves any configured SELECT
// builder, rewrites only GORM-generated SELECT and destination-PK qualifiers, and leaves
// caller-supplied qualifiers unchanged.
func installSelectAliasSync(txDB *gorm.DB) *gorm.DB {
	tx := txDB.Session(&gorm.Session{})
	builders := make(map[string]clause.ClauseBuilder, len(tx.ClauseBuilders)+1)
	for k, v := range tx.ClauseBuilders {
		builders[k] = v
	}
	prevSelect := builders["SELECT"]
	builders["SELECT"] = buildSelectClauseBuilder(prevSelect)
	tx.ClauseBuilders = builders
	tx.Statement.DB = tx
	return tx
}

func buildSelectClauseBuilder(prev clause.ClauseBuilder) clause.ClauseBuilder {
	return func(c clause.Clause, builder clause.Builder) {
		if stmt, ok := builder.(*gorm.Statement); ok {
			prevTable, alias := syncParentTableAlias(stmt)
			if alias != "" && alias != prevTable && prevTable != "" {
				if sel, ok := c.Expression.(clause.Select); ok {
					if parentCount, isGenerated := gormGeneratedParentSelectCount(stmt, sel, prevTable); isGenerated {
						cols := make([]clause.Column, len(sel.Columns))
						copy(cols, sel.Columns)
						for i := range parentCount {
							cols[i].Table = alias
						}
						sel.Columns = cols
						c.Expression = sel
					}
				}
				rewritePrimaryKeyWhereAlias(stmt, prevTable, alias)
			}
		}
		if prev != nil {
			prev(c, builder)
			return
		}
		c.Build(builder)
	}
}

func rewritePrimaryKeyWhereAlias(stmt *gorm.Statement, prevTable, alias string) {
	if stmt.Schema == nil || !stmt.ReflectValue.IsValid() ||
		stmt.ReflectValue.Kind() != reflect.Struct || stmt.ReflectValue.Type() != stmt.Schema.ModelType {
		return
	}
	where, ok := stmt.Clauses["WHERE"].Expression.(clause.Where)
	if !ok {
		return
	}
	type destPK struct {
		val    any
		dbName string
	}
	var expected []destPK
	for _, pk := range stmt.Schema.PrimaryFields {
		if v, isZero := pk.ValueOf(stmt.Context, stmt.ReflectValue); !isZero {
			expected = append(expected, destPK{dbName: pk.DBName, val: v})
		}
	}
	if len(expected) == 0 || len(where.Exprs) < len(expected) {
		return
	}

	// BuildQuerySQL appends destination primary-key predicates as a contiguous suffix of where.Exprs.
	start := len(where.Exprs) - len(expected)
	exprs := make([]clause.Expression, len(where.Exprs))
	copy(exprs, where.Exprs)
	for i, exp := range expected {
		eq, ok := exprs[start+i].(clause.Eq)
		if !ok {
			return
		}
		col, ok := eq.Column.(clause.Column)
		if !ok || col.Table != prevTable || col.Name != exp.dbName || !reflect.DeepEqual(eq.Value, exp.val) {
			return
		}
		col.Table = alias
		eq.Column = col
		exprs[start+i] = eq
	}
	where.Exprs = exprs
	c := stmt.Clauses["WHERE"]
	c.Expression = where
	stmt.Clauses["WHERE"] = c
}

func effectiveParentTable(stmt *gorm.Statement) string {
	if stmt == nil {
		return clause.CurrentTable
	}
	if c, ok := stmt.Clauses["FROM"]; ok {
		if from, ok := c.Expression.(clause.From); ok && len(from.Tables) > 0 {
			if from.Tables[0].Alias != "" {
				return from.Tables[0].Alias
			}
			if from.Tables[0].Name != "" && from.Tables[0].Name != clause.CurrentTable {
				return from.Tables[0].Name
			}
		}
	}
	if stmt.TableExpr != nil {
		if alias := extractTableExprAlias(stmt.TableExpr.SQL); alias != "" {
			return alias
		}
	}
	return clause.CurrentTable
}

type aliasAllocator struct {
	used   map[string]struct{}
	prefix string
	seq    int
}

func newAliasAllocator(prefix string, stmt *gorm.Statement, parentTable string) *aliasAllocator {
	used := make(map[string]struct{})
	if parentTable != "" && parentTable != clause.CurrentTable {
		used[strings.ToLower(parentTable)] = struct{}{}
	}
	if stmt != nil {
		if stmt.Table != "" {
			used[strings.ToLower(stmt.Table)] = struct{}{}
		}
		if stmt.Schema != nil && stmt.Schema.Table != "" {
			used[strings.ToLower(stmt.Schema.Table)] = struct{}{}
		}
	}
	return &aliasAllocator{prefix: prefix, used: used}
}

func (a *aliasAllocator) next() string {
	for {
		a.seq++
		candidate := a.prefix + strconv.Itoa(a.seq)
		key := strings.ToLower(candidate)
		if _, exists := a.used[key]; !exists {
			a.used[key] = struct{}{}
			return candidate
		}
	}
}

func resolveLiveField(s *schema.Schema, f *schema.Field) *schema.Field {
	if s != nil {
		if live, ok := s.FieldsByBindName[f.BindName()]; ok {
			return live
		}
	}
	return f
}

func resolveLiveRelation(s *schema.Schema, step relationStep) *schema.Relationship {
	if s == nil {
		return step.rel
	}
	s.Relationships.Mux.RLock()
	defer s.Relationships.Mux.RUnlock()

	if len(step.embeddedBindNames) > 1 {
		cur := &s.Relationships
		for _, part := range step.embeddedBindNames[:len(step.embeddedBindNames)-1] {
			cur = cur.EmbeddedRelations[part]
			if cur == nil {
				return step.rel
			}
		}
		if rel := cur.Relations[step.relName]; rel != nil {
			return rel
		}
	}
	if rel := s.Relationships.Relations[step.relName]; rel != nil {
		return rel
	}
	return step.rel
}

type tableAliasBuilder struct {
	clause.Builder
	childSchema *schema.Schema
	tableAlias  string
}

func rewriteCurrentTableValue(v any, childSchema *schema.Schema, tableAlias string) any {
	switch val := v.(type) {
	case clause.Column:
		if val.Table == clause.CurrentTable {
			val.Table = tableAlias
			if val.Name == clause.PrimaryKey && childSchema != nil {
				if childSchema.PrioritizedPrimaryField != nil {
					val.Name = childSchema.PrioritizedPrimaryField.DBName
				} else if len(childSchema.DBNames) > 0 {
					val.Name = childSchema.DBNames[0]
				}
			}
		}
		return val
	case clause.Table:
		if val.Name == clause.CurrentTable {
			val.Name = tableAlias
		}
		return val
	case clause.Interface:
		return &aliasedClause{iface: val, childSchema: childSchema, tableAlias: tableAlias}
	case clause.Expression:
		return &aliasedExpr{expr: val, childSchema: childSchema, tableAlias: tableAlias}
	default:
		return v
	}
}

func (t *tableAliasBuilder) WriteQuoted(field any) {
	t.Builder.WriteQuoted(rewriteCurrentTableValue(field, t.childSchema, t.tableAlias))
}

func (t *tableAliasBuilder) AddVar(writer clause.Writer, vars ...any) {
	rewritten := make([]any, len(vars))
	for i, v := range vars {
		rewritten[i] = rewriteCurrentTableValue(v, t.childSchema, t.tableAlias)
	}
	t.Builder.AddVar(writer, rewritten...)
}

type aliasedClause struct {
	iface       clause.Interface
	childSchema *schema.Schema
	tableAlias  string
}

func (a *aliasedClause) Name() string {
	return a.iface.Name()
}

func (a *aliasedClause) Build(builder clause.Builder) {
	a.iface.Build(&tableAliasBuilder{Builder: builder, childSchema: a.childSchema, tableAlias: a.tableAlias})
}

func (a *aliasedClause) MergeClause(c *clause.Clause) {
	a.iface.MergeClause(c)
	if c.Expression != nil {
		c.Expression = &aliasedExpr{expr: c.Expression, childSchema: a.childSchema, tableAlias: a.tableAlias}
	}
}

type aliasedExpr struct {
	expr        clause.Expression
	childSchema *schema.Schema
	tableAlias  string
}

func (a *aliasedExpr) Build(builder clause.Builder) {
	a.expr.Build(&tableAliasBuilder{Builder: builder, childSchema: a.childSchema, tableAlias: a.tableAlias})
}

type aliasedWhereExpr struct {
	childSchema *schema.Schema
	tableAlias  string
	where       clause.Where
}

func (a *aliasedWhereExpr) Build(builder clause.Builder) {
	writeByte(builder, '(')
	a.where.Build(&tableAliasBuilder{Builder: builder, childSchema: a.childSchema, tableAlias: a.tableAlias})
	writeByte(builder, ')')
}

type existsExpr struct {
	rel          *schema.Relationship
	parentTable  string
	alias        string
	joinAlias    string
	conditions   []clause.Expression
	nestedExists []*existsExpr
	unscoped     bool
	negated      bool
}

func (e *existsExpr) Build(builder clause.Builder) {
	if len(e.rel.References) == 0 {
		//nolint:errcheck // GORM AddError stores error on builder and returns it
		builder.AddError(NewError("IllegalStateError", "Unable to resolve relationship correlation metadata", "relation", e.rel.Name))
		return
	}
	stmt, _ := builder.(*gorm.Statement)
	var db *gorm.DB
	var stmtCtx context.Context
	if stmt != nil {
		db = stmt.DB
		stmtCtx = stmt.Context
	}

	var childClauses childQueryClauses
	var joinClauses childQueryClauses
	if !e.unscoped {
		var err error
		if childClauses, err = extractChildQueryClauses(stmtCtx, db, e.rel.FieldSchema, e.alias); err != nil {
			//nolint:errcheck // GORM AddError stores error on builder and returns it
			builder.AddError(err)
			return
		}
		if e.rel.Type == schema.Many2Many && e.rel.JoinTable != nil {
			if joinClauses, err = extractChildQueryClauses(stmtCtx, db, e.rel.JoinTable, e.joinAlias); err != nil {
				//nolint:errcheck // GORM AddError stores error on builder and returns it
				builder.AddError(err)
				return
			}
		}
	}

	if e.negated {
		writeSQL(builder, "NOT ")
	}
	writeSQL(builder, "EXISTS (SELECT 1 FROM ")
	builder.WriteQuoted(clause.Table{Name: e.rel.FieldSchema.Table, Alias: e.alias})

	var whereExprs []clause.Expression
	if e.rel.Type == schema.Many2Many && e.rel.JoinTable != nil {
		var onExprs []clause.Expression
		joinCols := make([]string, 0, len(e.rel.References))
		seenJoinCols := make(map[string]struct{}, len(e.rel.References))
		for _, ref := range e.rel.References {
			if _, ok := seenJoinCols[ref.ForeignKey.DBName]; !ok {
				seenJoinCols[ref.ForeignKey.DBName] = struct{}{}
				joinCols = append(joinCols, ref.ForeignKey.DBName)
			}
			if ref.OwnPrimaryKey {
				whereExprs = append(whereExprs, clause.Eq{
					Column: clause.Column{Table: e.parentTable, Name: ref.PrimaryKey.DBName},
					Value:  clause.Column{Table: e.joinAlias, Name: ref.ForeignKey.DBName},
				})
			} else {
				onExprs = append(onExprs, clause.Eq{
					Column: clause.Column{Table: e.alias, Name: ref.PrimaryKey.DBName},
					Value:  clause.Column{Table: e.joinAlias, Name: ref.ForeignKey.DBName},
				})
			}
		}
		writeSQL(builder, " INNER JOIN ")
		if len(joinClauses.joins) > 0 {
			writeIsolatedTableSource(builder, e.rel.JoinTable, e.joinAlias, joinClauses, joinCols)
		} else {
			builder.WriteQuoted(clause.Table{Name: e.rel.JoinTable.Table, Alias: e.joinAlias})
			whereExprs = append(whereExprs, joinClauses.where...)
		}
		writeSQL(builder, " ON ")
		writeAndExprs(builder, onExprs)
	} else {
		whereExprs = append(whereExprs, buildJoinConditions(e.rel, e.parentTable, e.alias)...)
	}

	writeAliasedJoins(builder, childClauses.joins, e.rel.FieldSchema, e.alias)
	whereExprs = append(whereExprs, childClauses.where...)
	whereExprs = append(whereExprs, e.conditions...)
	for _, nested := range e.nestedExists {
		whereExprs = append(whereExprs, nested)
	}

	writeSQL(builder, " WHERE ")
	writeAndExprs(builder, whereExprs)
	writeByte(builder, ')')
}

type relationGroup struct {
	rel          *schema.Relationship
	schema       *schema.Schema
	childrenBy   map[string]*relationGroup
	parentTable  string
	alias        string
	joinAlias    string
	conditions   []clause.Expression
	children     []*relationGroup
	negatedChild []*existsExpr
}

func (g *relationGroup) getOrCreateChild(step relationStep, alloc *aliasAllocator) *relationGroup {
	if g.childrenBy == nil {
		g.childrenBy = make(map[string]*relationGroup)
	}
	if existing, ok := g.childrenBy[step.pathKey]; ok {
		return existing
	}
	liveRel := resolveLiveRelation(g.schema, step)
	alias := alloc.next()
	child := &relationGroup{
		rel:         liveRel,
		schema:      liveRel.FieldSchema,
		parentTable: g.alias,
		alias:       alias,
	}
	if liveRel.Type == schema.Many2Many {
		child.joinAlias = alloc.next()
	}
	g.childrenBy[step.pathKey] = child
	g.children = append(g.children, child)
	return child
}

func (g *relationGroup) toExistsExpr(ctx queryBuildCtx) *existsExpr {
	expr := &existsExpr{
		rel:          g.rel,
		parentTable:  g.parentTable,
		alias:        g.alias,
		joinAlias:    g.joinAlias,
		conditions:   g.conditions,
		nestedExists: make([]*existsExpr, 0, len(g.children)+len(g.negatedChild)),
		unscoped:     ctx.unscoped,
	}
	for _, child := range g.children {
		expr.nestedExists = append(expr.nestedExists, child.toExistsExpr(ctx))
	}
	expr.nestedExists = append(expr.nestedExists, g.negatedChild...)
	return expr
}

type queryBuildCtx struct {
	stmt          *gorm.Statement
	rootSchema    *schema.Schema
	alloc         *aliasAllocator
	parentTable   string
	dialectorName string
	unscoped      bool
}

func newQueryBuildCtx(prefix string, stmt *gorm.Statement) queryBuildCtx {
	parentTable := effectiveParentTable(stmt)
	var rootSchema *schema.Schema
	dialectorName := ""
	unscoped := false
	if stmt != nil {
		rootSchema = stmt.Schema
		unscoped = stmt.Unscoped
		if stmt.DB != nil && stmt.Dialector != nil {
			dialectorName = stmt.Name()
		}
	}
	return queryBuildCtx{
		stmt:          stmt,
		rootSchema:    rootSchema,
		alloc:         newAliasAllocator(prefix, stmt, parentTable),
		parentTable:   parentTable,
		dialectorName: dialectorName,
		unscoped:      unscoped,
	}
}

type whereExpr struct {
	bound []boundCondition
}

func (w *whereExpr) Build(builder clause.Builder) {
	stmt, _ := builder.(*gorm.Statement)
	ctx := newQueryBuildCtx("_rel_", stmt)

	// Group conditions in Disjunctive Normal Form (OR of AND-branches), matching Spring Data JPA.
	var branches [][]boundCondition
	for i, bc := range w.bound {
		if i == 0 || bc.cond.mode == whereModes.OR {
			branches = append(branches, []boundCondition{bc})
		} else {
			branches[len(branches)-1] = append(branches[len(branches)-1], bc)
		}
	}

	orExprs := make([]clause.Expression, 0, len(branches))
	for _, branch := range branches {
		orExprs = append(orExprs, buildAndBranchExpr(branch, ctx))
	}

	if len(orExprs) == 1 {
		orExprs[0].Build(builder)
		return
	}
	clause.Or(orExprs...).Build(builder)
}

func buildAndBranchExpr(branch []boundCondition, ctx queryBuildCtx) clause.Expression {
	var exprs []clause.Expression
	rootGroup := &relationGroup{schema: ctx.rootSchema, alias: ctx.parentTable}

	for _, bc := range branch {
		cond := bc.cond
		if len(cond.relations) == 0 {
			liveField := resolveLiveField(ctx.rootSchema, cond.field)
			exprs = append(exprs, cond.columnExpr(ctx.parentTable, liveField.DBName, bc.args...))
			continue
		}

		// Relation-level IsNull / Null -> NOT EXISTS on the leaf relation.
		if cond.field == nil && cond.isNullCheck() {
			parent := rootGroup
			for _, step := range cond.relations[:len(cond.relations)-1] {
				parent = parent.getOrCreateChild(step, ctx.alloc)
			}
			leafRel := resolveLiveRelation(parent.schema, cond.relations[len(cond.relations)-1])
			alias := ctx.alloc.next()
			neg := &existsExpr{
				rel:         leafRel,
				parentTable: parent.alias,
				alias:       alias,
				unscoped:    ctx.unscoped,
				negated:     true,
			}
			if leafRel.Type == schema.Many2Many {
				neg.joinAlias = ctx.alloc.next()
			}
			if len(cond.relations) == 1 {
				exprs = append(exprs, neg)
			} else {
				parent.negatedChild = append(parent.negatedChild, neg)
			}
			continue
		}

		// Positive relation path: conditions in the same AND-branch share the same relation node
		// so multiple predicates on a relation must match the same child record.
		node := rootGroup
		for _, step := range cond.relations {
			node = node.getOrCreateChild(step, ctx.alloc)
		}
		if cond.field != nil {
			liveField := resolveLiveField(node.schema, cond.field)
			node.conditions = append(node.conditions, cond.columnExpr(node.alias, liveField.DBName, bc.args...))
		}
	}

	for _, child := range rootGroup.children {
		exprs = append(exprs, child.toExistsExpr(ctx))
	}

	if len(exprs) == 1 {
		return exprs[0]
	}
	return clause.And(exprs...)
}

func extractReorderedClause(expr clause.Expression) (clause.Expression, bool) {
	ob, ok := expr.(clause.OrderBy)
	if !ok {
		return nil, false
	}
	for i := len(ob.Columns) - 1; i >= 0; i-- {
		if ob.Columns[i].Reorder {
			ob.Columns = ob.Columns[i:]
			return ob, true
		}
	}
	return nil, false
}

func buildOrderByClauseBuilder(
	existing clause.Expression,
	variadic clause.Expression,
	parsed []*orderByQuery,
	appendPK bool,
) clause.ClauseBuilder {
	return func(c clause.Clause, builder clause.Builder) {
		later := c.Expression
		comp := &compositeOrderExpr{
			appendPK: appendPK,
		}
		if reorderedLater, ok := extractReorderedClause(later); ok {
			comp.later = reorderedLater
		} else if reorderedVariadic, ok := extractReorderedClause(variadic); ok {
			comp.variadic = reorderedVariadic
			comp.later = later
		} else {
			comp.existing = existing
			comp.parsed = parsed
			comp.variadic = variadic
			comp.later = later
		}

		writeSQL(builder, "ORDER BY ")
		comp.Build(builder)
	}
}

type compositeOrderExpr struct {
	existing clause.Expression
	variadic clause.Expression
	later    clause.Expression
	parsed   []*orderByQuery
	appendPK bool
}

func (c *compositeOrderExpr) Build(builder clause.Builder) {
	stmt, _ := builder.(*gorm.Statement)
	ctx := newQueryBuildCtx("_ord_", stmt)
	written := false

	writeSep := func() {
		if written {
			writeByte(builder, ',')
		}
		written = true
	}

	if c.existing != nil {
		writeSep()
		c.existing.Build(builder)
	}

	for _, o := range c.parsed {
		writeSep()
		buildOrderItem(builder, o, ctx)
	}

	if c.variadic != nil {
		writeSep()
		c.variadic.Build(builder)
	}

	if c.later != nil {
		writeSep()
		c.later.Build(builder)
	}

	if c.appendPK {
		if ctx.rootSchema != nil && len(ctx.rootSchema.PrimaryFields) > 0 {
			for _, pk := range ctx.rootSchema.PrimaryFields {
				writeSep()
				builder.WriteQuoted(clause.Column{Table: ctx.parentTable, Name: pk.DBName})
			}
		} else {
			writeSep()
			builder.WriteQuoted(clause.Column{Table: ctx.parentTable, Name: clause.PrimaryKey})
		}
	}
}

func buildOrderItem(builder clause.Builder, o *orderByQuery, ctx queryBuildCtx) {
	if len(o.relations) == 0 {
		liveField := resolveLiveField(ctx.rootSchema, o.field)
		builder.WriteQuoted(clause.Column{Table: ctx.parentTable, Name: liveField.DBName})
		if o.order.Compare(orderSortings.DESC) == 0 {
			writeSQL(builder, " DESC")
		}
		return
	}

	buildOrderSubquery(builder, o, ctx)
	if o.order.Compare(orderSortings.DESC) == 0 {
		writeSQL(builder, " DESC")
	}
}

func buildOrderSubquery(builder clause.Builder, o *orderByQuery, ctx queryBuildCtx) {
	// Build a correlated scalar subquery returning at most one row per parent (TOP 1 on SQL Server,
	// LIMIT 1 otherwise), with a deterministic primary-key tiebreaker when defined. This preserves
	// parent row cardinality even when a HasOne foreign key lacks a DB unique constraint and never
	// interferes with caller-supplied FROM / JOIN clauses.
	curSchema := ctx.rootSchema
	rels := make([]*schema.Relationship, len(o.relations))
	aliases := make([]string, len(o.relations))
	for i, step := range o.relations {
		liveRel := resolveLiveRelation(curSchema, step)
		if len(liveRel.References) == 0 {
			//nolint:errcheck // GORM AddError stores error on builder and returns it
			builder.AddError(NewError("IllegalStateError", "Unable to resolve relationship correlation metadata", "relation", liveRel.Name))
			return
		}
		rels[i] = liveRel
		aliases[i] = ctx.alloc.next()
		curSchema = liveRel.FieldSchema
	}

	var db *gorm.DB
	var stmtCtx context.Context
	if ctx.stmt != nil {
		db = ctx.stmt.DB
		stmtCtx = ctx.stmt.Context
	}
	hopClauses := make([]childQueryClauses, len(rels))
	if !ctx.unscoped {
		for i, rel := range rels {
			var err error
			if hopClauses[i], err = extractChildQueryClauses(stmtCtx, db, rel.FieldSchema, aliases[i]); err != nil {
				//nolint:errcheck // GORM AddError stores error on builder and returns it
				builder.AddError(err)
				return
			}
		}
	}

	leafAlias := aliases[len(aliases)-1]
	leafField := resolveLiveField(curSchema, o.field)
	isSQLServer := ctx.dialectorName == sqlServerDialectorName

	if isSQLServer {
		writeSQL(builder, "(SELECT TOP 1 ")
	} else {
		writeSQL(builder, "(SELECT ")
	}
	builder.WriteQuoted(clause.Column{Table: leafAlias, Name: leafField.DBName})
	multiHop := len(rels) > 1
	writeSQL(builder, " FROM ")
	var hop0Where []clause.Expression
	if multiHop && len(hopClauses[0].joins) > 0 {
		writeIsolatedTableSource(builder, rels[0].FieldSchema, aliases[0], hopClauses[0], requiredOrderHopColumns(rels, 0, leafField))
	} else {
		builder.WriteQuoted(clause.Table{Name: rels[0].FieldSchema.Table, Alias: aliases[0]})
		writeAliasedJoins(builder, hopClauses[0].joins, rels[0].FieldSchema, aliases[0])
		hop0Where = hopClauses[0].where
	}

	for i := 1; i < len(rels); i++ {
		writeSQL(builder, " INNER JOIN ")
		var hopWhere []clause.Expression
		if len(hopClauses[i].joins) > 0 {
			writeIsolatedTableSource(builder, rels[i].FieldSchema, aliases[i], hopClauses[i], requiredOrderHopColumns(rels, i, leafField))
		} else {
			builder.WriteQuoted(clause.Table{Name: rels[i].FieldSchema.Table, Alias: aliases[i]})
			hopWhere = hopClauses[i].where
		}
		writeSQL(builder, " ON ")
		onExprs := buildJoinConditions(rels[i], aliases[i-1], aliases[i])
		onExprs = append(onExprs, hopWhere...)
		writeAndExprs(builder, onExprs)
	}

	whereExprs := buildJoinConditions(rels[0], ctx.parentTable, aliases[0])
	whereExprs = append(whereExprs, hop0Where...)
	writeSQL(builder, " WHERE ")
	writeAndExprs(builder, whereExprs)

	var tieBreakers []clause.Column
	for i, rel := range rels {
		for _, pk := range rel.FieldSchema.PrimaryFields {
			tieBreakers = append(tieBreakers, clause.Column{Table: aliases[i], Name: pk.DBName})
		}
	}
	if len(tieBreakers) > 0 {
		writeSQL(builder, " ORDER BY ")
		for i, col := range tieBreakers {
			if i > 0 {
				writeByte(builder, ',')
			}
			builder.WriteQuoted(col)
		}
	}

	if isSQLServer {
		writeByte(builder, ')')
	} else {
		writeSQL(builder, " LIMIT 1)")
	}
}

func buildJoinConditions(rel *schema.Relationship, parentTable, targetAlias string) []clause.Expression {
	exprs := make([]clause.Expression, 0, len(rel.References))
	for _, ref := range rel.References {
		switch {
		case ref.OwnPrimaryKey:
			exprs = append(exprs, clause.Eq{
				Column: clause.Column{Table: parentTable, Name: ref.PrimaryKey.DBName},
				Value:  clause.Column{Table: targetAlias, Name: ref.ForeignKey.DBName},
			})
		case ref.PrimaryValue == "":
			exprs = append(exprs, clause.Eq{
				Column: clause.Column{Table: parentTable, Name: ref.ForeignKey.DBName},
				Value:  clause.Column{Table: targetAlias, Name: ref.PrimaryKey.DBName},
			})
		default:
			exprs = append(exprs, clause.Eq{
				Column: clause.Column{Table: targetAlias, Name: ref.ForeignKey.DBName},
				Value:  ref.PrimaryValue,
			})
		}
	}
	return exprs
}

type childQueryClauses struct {
	joins []clause.Join
	where []clause.Expression
}

func extractChildQueryClauses(stmtCtx context.Context, db *gorm.DB, s *schema.Schema, tableAlias string) (childQueryClauses, error) {
	if len(s.QueryClauses) == 0 {
		return childQueryClauses{}, nil
	}
	tmpStmt := gorm.Statement{
		DB:      db,
		Context: stmtCtx,
		Table:   tableAlias,
		Schema:  s,
		Clauses: map[string]clause.Clause{},
	}
	for _, qc := range s.QueryClauses {
		tmpStmt.AddClause(qc)
	}

	var out childQueryClauses
	for name, c := range tmpStmt.Clauses {
		decorated := c.BeforeExpression != nil || c.AfterNameExpression != nil || c.AfterExpression != nil
		if c.Expression == nil && c.Builder == nil && !decorated {
			continue
		}
		if name == "WHERE" && c.Builder == nil && !decorated {
			//nolint:revive // not needed
			switch expr := c.Expression.(type) {
			case clause.Where:
				if len(expr.Exprs) > 0 {
					out.where = []clause.Expression{&aliasedWhereExpr{where: expr, childSchema: s, tableAlias: tableAlias}}
				}
				continue
			case clause.Expr:
				if strings.TrimSpace(expr.SQL) != "" {
					expr.SQL = terminateTrailingComment(expr.SQL)
					out.where = []clause.Expression{&aliasedWhereExpr{
						where:       clause.Where{Exprs: []clause.Expression{expr}},
						childSchema: s,
						tableAlias:  tableAlias,
					}}
				}
				continue
			}
		}
		if name == "FROM" && c.Builder == nil && !decorated {
			if from, ok := c.Expression.(clause.From); ok && len(from.Tables) == 0 && len(from.Joins) > 0 {
				out.joins = from.Joins
				continue
			}
		}
		return childQueryClauses{}, NewError("UnsupportedQueryClauseError", "Unsupported relationship QueryClause: "+name, "clause", name)
	}
	return out, nil
}

func terminateTrailingComment(sql string) string {
	lastLine := sql[strings.LastIndexByte(sql, '\n')+1:]
	if strings.Contains(lastLine, "--") || strings.Contains(lastLine, "#") {
		return sql + "\n"
	}
	return sql
}

func requiredOrderHopColumns(rels []*schema.Relationship, hopIdx int, leafField *schema.Field) []string {
	seen := make(map[string]struct{})
	var cols []string
	add := func(name string) {
		if _, ok := seen[name]; !ok {
			seen[name] = struct{}{}
			cols = append(cols, name)
		}
	}
	for _, ref := range rels[hopIdx].References {
		if ref.OwnPrimaryKey || ref.PrimaryValue != "" {
			add(ref.ForeignKey.DBName)
		} else {
			add(ref.PrimaryKey.DBName)
		}
	}
	if hopIdx+1 < len(rels) {
		for _, ref := range rels[hopIdx+1].References {
			if ref.OwnPrimaryKey {
				add(ref.PrimaryKey.DBName)
			} else if ref.PrimaryValue == "" {
				add(ref.ForeignKey.DBName)
			}
		}
	}
	for _, pk := range rels[hopIdx].FieldSchema.PrimaryFields {
		add(pk.DBName)
	}
	if hopIdx == len(rels)-1 && leafField != nil {
		add(leafField.DBName)
	}
	return cols
}

func writeIsolatedTableSource(builder clause.Builder, s *schema.Schema, alias string, hc childQueryClauses, cols []string) {
	writeSQL(builder, "(SELECT ")
	for i, col := range cols {
		if i > 0 {
			writeByte(builder, ',')
		}
		builder.WriteQuoted(clause.Column{Table: alias, Name: col})
	}
	writeSQL(builder, " FROM ")
	builder.WriteQuoted(clause.Table{Name: s.Table, Alias: alias})
	writeAliasedJoins(builder, hc.joins, s, alias)
	if len(hc.where) > 0 {
		writeSQL(builder, " WHERE ")
		writeAndExprs(builder, hc.where)
	}
	writeSQL(builder, ") AS ")
	builder.WriteQuoted(clause.Table{Name: alias})
}

func writeAliasedJoins(builder clause.Builder, joins []clause.Join, childSchema *schema.Schema, tableAlias string) {
	if len(joins) == 0 {
		return
	}
	tab := &tableAliasBuilder{Builder: builder, childSchema: childSchema, tableAlias: tableAlias}
	for _, j := range joins {
		writeByte(builder, ' ')
		j.Build(tab)
	}
}

func writeAndExprs(builder clause.Builder, exprs []clause.Expression) {
	for i, expr := range exprs {
		if i > 0 {
			writeSQL(builder, " AND ")
		}
		expr.Build(builder)
	}
}

func writeSQL(builder clause.Builder, s string) {
	if _, err := builder.WriteString(s); err != nil {
		//nolint:errcheck // GORM AddError stores error on builder and returns it
		builder.AddError(err)
	}
}

func writeByte(builder clause.Builder, b byte) {
	if err := builder.WriteByte(b); err != nil {
		//nolint:errcheck // GORM AddError stores error on builder and returns it
		builder.AddError(err)
	}
}

func sliceToAny(v any) []any {
	rv := reflect.ValueOf(v)
	res := make([]any, rv.Len())
	for i := range rv.Len() {
		res[i] = rv.Index(i).Interface()
	}
	return res
}
