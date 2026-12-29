package core

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"

	. "github.com/BeamFoundry/rays/pkg/core"
	. "github.com/BeamFoundry/rays/pkg/lang"
	. "github.com/BeamFoundry/rays/pkg/util"
	. "github.com/BeamFoundry/rays/pkg/util/stream"
)

const (
	maxRelationDepth     = 10
	illegalArgumentError = "IllegalArgumentError"
	prefixBy             = "By"
	conjunctionAnd       = "And"
	conjunctionOr        = "Or"
	orderByKeyword       = "OrderBy"
	dirAsc               = "Asc"
	dirDesc              = "Desc"
	orderByClauseName    = "ORDER BY"
)

type operatorToken struct {
	name string
	op   operator
}

type matchCandidate struct {
	field *schema.Field
	rel   *schema.Relationship
	name  string
}

type expectedArg struct {
	field       *schema.Field
	stringOnly  bool
	sliceOfType bool
}

type nestedFailKey struct {
	schema   *schema.Schema
	s        string
	remDepth int
}

type gormQueryBuilder[T any, ID comparable] struct {
	logger          Logging
	schema          *schema.Schema
	schemaErr       error
	parseCache      *sync.Map
	candidatesCache map[*schema.Schema][]matchCandidate
	operators       []operatorToken
	nullOperators   []operatorToken
}

func (this gormQueryBuilder[T, ID]) New(logger Logging) *gormQueryBuilder[T, ID] {
	this.logger = logger
	this.parseCache = &sync.Map{}
	this.candidatesCache = make(map[*schema.Schema][]matchCandidate)

	var model T
	this.schema, this.schemaErr = schema.Parse(&model, this.parseCache, schema.NamingStrategy{})

	opNames := []string{
		"GreaterThanOrEqual", "LessThanOrEqual",
		"IsNotNull", "NotNull",
		"GreaterThan", "LessThan",
		"NotLike", "Between",
		"Equals", "IsNull", "NotIn",
		"After", "Before", "Null", "Like",
		"Not", "In", "Is",
	}
	this.operators = buildOperatorTokens(opNames)
	this.nullOperators = buildOperatorTokens([]string{"IsNotNull", "NotNull", "IsNull", "Null"})
	return &this
}

func buildOperatorTokens(names []string) []operatorToken {
	sorted := slices.SortedFunc(slices.Values(names), func(a, b string) int {
		if len(b) != len(a) {
			return len(b) - len(a)
		}
		return strings.Compare(b, a)
	})
	tokens := make([]operatorToken, 0, len(sorted))
	for _, name := range sorted {
		var op operator
		if err := (&op).From(strings.ToUpper(name)); err == nil {
			tokens = append(tokens, operatorToken{name: name, op: op})
		}
	}
	return tokens
}

func unwrapRelationElemType(t reflect.Type) (reflect.Type, bool) {
	toMany := false
	for {
		switch t.Kind() {
		case reflect.Pointer:
			t = t.Elem()
		case reflect.Slice, reflect.Array:
			toMany = true
			t = t.Elem()
		default:
			return t, toMany
		}
	}
}

func collectRelationships(s *schema.Schema, parseCache *sync.Map) []*schema.Relationship {
	var result []*schema.Relationship
	seen := make(map[string]struct{})
	var walk func(r *schema.Relationships)
	walk = func(r *schema.Relationships) {
		r.Mux.RLock()
		defer r.Mux.RUnlock()
		for _, rel := range r.Relations {
			if rel.Field == nil || !rel.Field.StructField.IsExported() || rel.FieldSchema == nil {
				continue
			}
			key := newRelationStep(rel).pathKey
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			result = append(result, rel)
		}
		for _, sub := range r.EmbeddedRelations {
			walk(sub)
		}
	}
	walk(&s.Relationships)

	// Fallback discovery for relationship fields skipped when default-namer schema.Parse stops
	// early on a naming-strategy-dependent foreign key; live references resolve from stmt.Schema.
	for _, f := range s.Fields {
		if f.DBName != "" || !f.StructField.IsExported() {
			continue
		}
		if f.DataType != "" || f.GORMDataType != "" || (!f.Creatable && !f.Updatable && !f.Readable) {
			continue
		}
		elemType, toMany := unwrapRelationElemType(f.FieldType)
		if elemType.Kind() != reflect.Struct {
			continue
		}
		placeholder := &schema.Relationship{Name: f.Name, Field: f, Schema: s}
		key := newRelationStep(placeholder).pathKey
		if _, exists := seen[key]; exists {
			continue
		}
		//nolint:errcheck // Partial child schema is usable for compile-time field discovery; live metadata resolves from stmt.Schema
		childSchema, _ := schema.Parse(reflect.New(elemType).Interface(), parseCache, schema.NamingStrategy{})
		switch {
		case f.TagSettings["MANY2MANY"] != "":
			placeholder.Type = schema.Many2Many
		case toMany:
			placeholder.Type = schema.HasMany
		default:
			placeholder.Type = schema.HasOne
		}
		placeholder.FieldSchema = childSchema
		seen[key] = struct{}{}
		result = append(result, placeholder)
	}

	return result
}

func (this *gormQueryBuilder[T, ID]) candidatesFor(s *schema.Schema) []matchCandidate {
	if cached, ok := this.candidatesCache[s]; ok {
		return cached
	}

	seen := make(map[string]int)
	var candidates []matchCandidate

	for _, f := range s.Fields {
		if f.DBName == "" || !f.StructField.IsExported() {
			continue
		}
		name := fieldMatchName(s.ModelType, f)
		if prevIdx, exists := seen[name]; exists {
			if len(f.BindNames) < len(candidates[prevIdx].field.BindNames) {
				candidates[prevIdx].field = f
			}
			continue
		}
		seen[name] = len(candidates)
		candidates = append(candidates, matchCandidate{name: name, field: f})
	}

	for _, rel := range collectRelationships(s, this.parseCache) {
		name := fieldMatchName(s.ModelType, rel.Field)
		candidates = append(candidates, matchCandidate{name: name, rel: rel})
	}

	slices.SortFunc(candidates, func(a, b matchCandidate) int {
		if len(b.name) != len(a.name) {
			return len(b.name) - len(a.name)
		}
		if a.field != nil && b.field == nil {
			return -1
		}
		if a.field == nil && b.field != nil {
			return 1
		}
		return strings.Compare(b.name, a.name)
	})

	this.candidatesCache[s] = candidates
	return candidates
}

func hasEmbeddedPrefix(sf *reflect.StructField) bool {
	return strings.Contains(strings.ToUpper(sf.Tag.Get("gorm")), "EMBEDDEDPREFIX:")
}

func fieldMatchName(rootType reflect.Type, f *schema.Field) string {
	if len(f.BindNames) == 1 {
		return f.BindNames[0]
	}

	curType := rootType
	parts := make([]string, 0, len(f.BindNames))
	for i, part := range f.BindNames {
		isLast := i == len(f.BindNames)-1
		sf, _ := curType.FieldByName(part)
		if !sf.Anonymous || isLast || hasEmbeddedPrefix(&sf) {
			parts = append(parts, part)
		}
		curType = sf.Type
		for curType.Kind() == reflect.Pointer {
			curType = curType.Elem()
		}
	}
	return strings.Join(parts, "")
}

func hasConditionBoundary(s string) bool {
	return s == "" || strings.HasPrefix(s, conjunctionAnd) || strings.HasPrefix(s, conjunctionOr)
}

func (this *gormQueryBuilder[T, ID]) parseFirstCondition(s string) ([]*whereQuery, Error) {
	rest := strings.TrimPrefix(s, prefixBy)
	if rest == "" {
		return nil, NewError(illegalArgumentError, "Could not match a valid T field for condition")
	}
	return this.parseConditionAtSchema(
		this.schema,
		nil,
		whereModes.AND,
		rest,
		0,
		make(map[string]struct{}),
		make(map[nestedFailKey]struct{}),
	)
}

func (this *gormQueryBuilder[T, ID]) parseNextConditions(
	s string,
	failed map[string]struct{},
	nestedFailed map[nestedFailKey]struct{},
) ([]*whereQuery, Error) {
	if s == "" {
		return nil, nil
	}
	if _, knownFail := failed[s]; knownFail {
		return nil, NewError(illegalArgumentError, "Could not match a valid T field for condition")
	}

	mode := whereModes.AND
	rest := s
	if strings.HasPrefix(rest, conjunctionAnd) {
		rest = rest[len(conjunctionAnd):]
	} else {
		rest = rest[len(conjunctionOr):]
		mode = whereModes.OR
	}

	if rest == "" {
		failed[s] = struct{}{}
		return nil, NewError(illegalArgumentError, "Could not match a valid T field for condition")
	}

	res, err := this.parseConditionAtSchema(this.schema, nil, mode, rest, 0, failed, nestedFailed)
	if err != nil {
		failed[s] = struct{}{}
		return nil, err
	}
	return res, nil
}

func (this *gormQueryBuilder[T, ID]) parseConditionAtSchema(
	curSchema *schema.Schema,
	relPath []relationStep,
	mode whereMode,
	s string,
	depth int,
	failed map[string]struct{},
	nestedFailed map[nestedFailKey]struct{},
) ([]*whereQuery, Error) {
	var failKey nestedFailKey
	if depth > 0 {
		failKey = nestedFailKey{schema: curSchema, s: s, remDepth: maxRelationDepth - depth}
		if _, knownFail := nestedFailed[failKey]; knownFail {
			return nil, NewError(illegalArgumentError, "Could not match a valid T field for condition")
		}
	}

	for _, cand := range this.candidatesFor(curSchema) {
		if !strings.HasPrefix(s, cand.name) {
			continue
		}
		rest := s[len(cand.name):]

		if cand.field != nil {
			// Try explicit operators (longest first).
			for _, tok := range this.operators {
				if !strings.HasPrefix(rest, tok.name) {
					continue
				}
				afterOp := rest[len(tok.name):]
				if !hasConditionBoundary(afterOp) {
					continue
				}
				tail, err := this.parseNextConditions(afterOp, failed, nestedFailed)
				if err != nil {
					continue
				}
				w := &whereQuery{
					field:     cand.field,
					relations: relPath,
					mode:      mode,
					operator:  tok.op,
				}
				return append([]*whereQuery{w}, tail...), nil
			}

			// Try implicit IS operator.
			if hasConditionBoundary(rest) {
				tail, err := this.parseNextConditions(rest, failed, nestedFailed)
				if err == nil {
					w := &whereQuery{
						field:     cand.field,
						relations: relPath,
						mode:      mode,
						operator:  operators.IS,
					}
					return append([]*whereQuery{w}, tail...), nil
				}
			}
			continue
		}

		if cand.rel != nil && depth < maxRelationDepth {
			nextPath := make([]relationStep, len(relPath)+1)
			copy(nextPath, relPath)
			nextPath[len(relPath)] = newRelationStep(cand.rel)

			// 1. Descend into the related schema to filter on a nested field or sub-relation.
			if rest != "" {
				if res, err := this.parseConditionAtSchema(cand.rel.FieldSchema, nextPath, mode, rest, depth+1, failed, nestedFailed); err == nil {
					return res, nil
				}
			}

			// 2. Match relation-level nullability checks (e.g. ByAddressIsNull / ByAddressesIsNotNull).
			for _, tok := range this.nullOperators {
				if !strings.HasPrefix(rest, tok.name) {
					continue
				}
				afterOp := rest[len(tok.name):]
				if !hasConditionBoundary(afterOp) {
					continue
				}
				tail, err := this.parseNextConditions(afterOp, failed, nestedFailed)
				if err != nil {
					continue
				}
				w := &whereQuery{
					relations: nextPath,
					mode:      mode,
					operator:  tok.op,
				}
				return append([]*whereQuery{w}, tail...), nil
			}
		}
	}

	if depth > 0 {
		nestedFailed[failKey] = struct{}{}
	}
	return nil, NewError(illegalArgumentError, "Could not match a valid T field for condition")
}

func (this *gormQueryBuilder[T, ID]) parseOrders(
	s string,
	failed map[string]struct{},
	nestedFailed map[nestedFailKey]struct{},
) ([]*orderByQuery, Error) {
	if s == "" {
		return nil, nil
	}
	if _, knownFail := failed[s]; knownFail {
		return nil, NewError(illegalArgumentError, "Could not match a valid T field for condition")
	}
	res, err := this.parseOrderAtSchema(this.schema, nil, s, 0, failed, nestedFailed)
	if err != nil {
		failed[s] = struct{}{}
		return nil, err
	}
	return res, nil
}

func (this *gormQueryBuilder[T, ID]) parseOrderAtSchema(
	curSchema *schema.Schema,
	relPath []relationStep,
	s string,
	depth int,
	failed map[string]struct{},
	nestedFailed map[nestedFailKey]struct{},
) ([]*orderByQuery, Error) {
	var failKey nestedFailKey
	if depth > 0 {
		failKey = nestedFailKey{schema: curSchema, s: s, remDepth: maxRelationDepth - depth}
		if _, knownFail := nestedFailed[failKey]; knownFail {
			return nil, NewError(illegalArgumentError, "Could not match a valid T field for condition")
		}
	}

	var toManyErr Error

	for _, cand := range this.candidatesFor(curSchema) {
		if !strings.HasPrefix(s, cand.name) {
			continue
		}
		rest := s[len(cand.name):]

		if cand.field != nil {
			// Explicit Asc.
			if strings.HasPrefix(rest, dirAsc) {
				if tail, err := this.parseOrders(rest[len(dirAsc):], failed, nestedFailed); err == nil {
					o := &orderByQuery{field: cand.field, relations: relPath, order: orderSortings.ASC}
					return append([]*orderByQuery{o}, tail...), nil
				}
			}
			// Explicit Desc.
			if strings.HasPrefix(rest, dirDesc) {
				if tail, err := this.parseOrders(rest[len(dirDesc):], failed, nestedFailed); err == nil {
					o := &orderByQuery{field: cand.field, relations: relPath, order: orderSortings.DESC}
					return append([]*orderByQuery{o}, tail...), nil
				}
			}
			// Implicit Asc.
			if tail, err := this.parseOrders(rest, failed, nestedFailed); err == nil {
				o := &orderByQuery{field: cand.field, relations: relPath, order: orderSortings.ASC}
				return append([]*orderByQuery{o}, tail...), nil
			}
			continue
		}

		if cand.rel != nil {
			if cand.rel.Type == schema.HasMany || cand.rel.Type == schema.Many2Many {
				toManyErr = NewError(illegalArgumentError, "Ordering by a to-many relationship field is not supported")
				continue
			}
			if depth < maxRelationDepth && rest != "" {
				nextPath := make([]relationStep, len(relPath)+1)
				copy(nextPath, relPath)
				nextPath[len(relPath)] = newRelationStep(cand.rel)
				if res, err := this.parseOrderAtSchema(cand.rel.FieldSchema, nextPath, rest, depth+1, failed, nestedFailed); err == nil {
					return res, nil
				}
			}
		}
	}

	if toManyErr != nil {
		return nil, toManyErr
	}
	if depth > 0 {
		nestedFailed[failKey] = struct{}{}
	}
	return nil, NewError(illegalArgumentError, "Could not match a valid T field for condition")
}

func (this *gormQueryBuilder[T, ID]) Build(function *reflect.StructField) (*gormQuery[T, ID], Error) {
	if this.schema == nil {
		return nil, NewWrappedError(illegalArgumentError, this.schemaErr)
	}

	name := CaseUtils(function.Name).Capitalize().String()

	// 1. Verify Prefix.
	if !String(name).StartsWith("Find") && !String(name).StartsWith("Query") && !String(name).StartsWith("List") && !String(name).StartsWith("Stream") {
		return nil, NewError(illegalArgumentError, "Function name must start with Find, Query, List, or Stream")
	}

	// 2. Find the "By" separator.
	byIndex := Strings(name).Index(prefixBy)
	if byIndex == -1 {
		return nil, NewError(illegalArgumentError, "Function name must contain 'By'")
	}

	// 3. Extract the Condition and OrderBy segments.
	predicateStr := name[byIndex:]
	conditionStr := predicateStr
	orderStr := ""

	orderByIndex := Strings(predicateStr).LastIndex(orderByKeyword)
	if orderByIndex != -1 {
		conditionStr = predicateStr[:orderByIndex]
		orderStr = predicateStr[orderByIndex+len(orderByKeyword):]
		if orderStr == "" {
			return nil, NewError(illegalArgumentError, "Expected field name after 'OrderBy'")
		}
	}

	query := &gormQuery[T, ID]{
		logger:   this.logger,
		function: function,
	}

	this.logger.Debug("Analyzing function", "name", name, "predicate", predicateStr, "condition", conditionStr, "order", orderStr)

	// 4. Parse Conditions.
	conditions, err := this.parseFirstCondition(conditionStr)
	if err != nil {
		return nil, err
	}
	for _, condition := range conditions {
		this.logger.Debug("Added Condition", "field", conditionFieldLogName(condition), "operator", condition.Operator())
	}
	query.conditions = conditions

	// 5. Parse Orders.
	if orderStr != "" {
		orders, err := this.parseOrders(orderStr, make(map[string]struct{}), make(map[nestedFailKey]struct{}))
		if err != nil {
			return nil, err
		}
		for _, order := range orders {
			this.logger.Debug("Added ordering", "field", orderFieldLogName(order), "order", order.order.String())
		}
		query.orders = orders
	}

	if err := query.validate(); err != nil {
		return nil, err
	}

	return query, nil
}

func conditionFieldLogName(c *whereQuery) string {
	parts := make([]string, 0, len(c.relations)+1)
	for _, r := range c.relations {
		parts = append(parts, r.pathKey)
	}
	if c.field != nil {
		parts = append(parts, c.field.Name)
	}
	return strings.Join(parts, ".")
}

func orderFieldLogName(o *orderByQuery) string {
	parts := make([]string, 0, len(o.relations)+1)
	for _, r := range o.relations {
		parts = append(parts, r.pathKey)
	}
	if o.field != nil {
		parts = append(parts, o.field.Name)
	}
	return strings.Join(parts, ".")
}

type gormQuery[T any, ID comparable] struct {
	logger     Logging
	function   *reflect.StructField
	conditions []*whereQuery
	orders     []*orderByQuery
}

func argMatches(actual reflect.Type, exp expectedArg) bool {
	if exp.stringOnly {
		return actual == reflect.TypeFor[string]()
	}
	if exp.sliceOfType {
		return actual == reflect.SliceOf(exp.field.FieldType) || actual == reflect.SliceOf(exp.field.IndirectFieldType)
	}
	return actual == exp.field.FieldType || actual == exp.field.IndirectFieldType
}

func (this *gormQuery[T, ID]) validate() Error {
	entity := reflect.TypeFor[T]()

	// Build expected argument checkers from parsed clauses.
	var expectedArgs []expectedArg
	for _, cond := range this.conditions {
		switch cond.operator {
		case operators.ISNULL, operators.NULL, operators.ISNOTNULL, operators.NOTNULL:
			// 0 arguments.
		case operators.BETWEEN:
			expectedArgs = append(expectedArgs, expectedArg{field: cond.field}, expectedArg{field: cond.field})
		case operators.IN, operators.NOTIN:
			expectedArgs = append(expectedArgs, expectedArg{field: cond.field, sliceOfType: true})
		case operators.LIKE, operators.NOTLIKE:
			expectedArgs = append(expectedArgs, expectedArg{stringOnly: true})
		default:
			expectedArgs = append(expectedArgs, expectedArg{field: cond.field})
		}
	}

	numIn := this.function.Type.NumIn()

	// Check if trailing argument is variadic/optional OrmQueryFunc.
	if numIn == len(expectedArgs)+1 &&
		this.function.Type.IsVariadic() &&
		this.function.Type.In(len(expectedArgs)).Elem() == reflect.TypeFor[OrmQueryFunc]() {
		numIn--
	}

	if len(expectedArgs) != numIn {
		return NewError(illegalArgumentError, "Argument count mismatch between function definition and parsed queries")
	}

	for i, exp := range expectedArgs {
		if !argMatches(this.function.Type.In(i), exp) {
			return NewError(illegalArgumentError, "Argument type mismatch for condition parameters")
		}
	}

	if this.function.Type.NumOut() == 0 {
		return NewError(illegalArgumentError, "Invalid return type; must be *T, []T, Optional[*T], Stream[T] or *gorm.DB")
	}

	retType := this.function.Type.Out(0)
	ptrTType := reflect.PointerTo(entity)
	sliceTType := reflect.SliceOf(entity)
	optionalTType := reflect.TypeFor[Optional[*T]]()
	gormType := reflect.TypeFor[*gorm.DB]()
	streamTType := reflect.TypeFor[Stream[T]]()

	if retType != ptrTType && retType != sliceTType && retType != optionalTType && retType != gormType && retType != streamTType {
		return NewError(illegalArgumentError, "Invalid return type; must be *T, []T, Optional[*T], Stream[T] or *gorm.DB")
	}

	this.logger.Info("Created repository function", "entity", entity, "function", this.function.Name)
	return nil
}

func (this *gormQuery[T, ID]) Query(txProvider func() GormTransactional) func(in []reflect.Value) []reflect.Value {
	hasError := this.function.Type.NumOut() > 1 && this.function.Type.Out(1) == reflect.TypeFor[Error]()
	return this.queryFunc(txProvider, hasError, hasError)
}

func (this *gormQuery[T, ID]) QueryReportingError(txProvider func() GormTransactional) func(in []reflect.Value) []reflect.Value {
	hasError := this.function.Type.NumOut() > 1 && this.function.Type.Out(1) == reflect.TypeFor[Error]()
	return this.queryFunc(txProvider, hasError, true)
}

//nolint:revive // flag-parameter: hasError controls public Error/not-found semantics while appendErr adds a synthetic Error for cache wrappers
func (this *gormQuery[T, ID]) queryFunc(txProvider func() GormTransactional, hasError, appendErr bool) func(in []reflect.Value) []reflect.Value {
	output := this.function.Type.Out(0)
	one := output == reflect.TypeFor[*T]()
	multi := output.Kind() == reflect.Slice
	optional := output == reflect.TypeFor[Optional[*T]]()
	stream := output == reflect.TypeFor[Stream[T]]()
	appendPK := one || optional

	return func(in []reflect.Value) []reflect.Value {
		tx := txProvider()
		var model T
		db := tx.Get().Model(&model)
		if appendPK {
			db = db.Limit(1)
		}

		bound := make([]boundCondition, 0, len(this.conditions))
		index := 0
		for _, condition := range this.conditions {
			args := make([]any, 0, condition.NumArgs())
			for i := index; i < index+condition.NumArgs(); i++ {
				args = append(args, in[i].Interface())
			}
			this.logger.Trace("Adding condition", "type", condition, "args", args)
			bound = append(bound, boundCondition{cond: condition, args: args})
			index += condition.NumArgs()
		}

		var variadic []OrmQueryFunc
		if this.function.Type.NumIn() == index+1 && this.function.Type.IsVariadic() {
			if this.function.Type.In(index).Elem() == reflect.TypeFor[OrmQueryFunc]() {
				if q, ok := in[index].Interface().([]OrmQueryFunc); ok {
					this.logger.Trace("Function is Variadic", "function", this.function.Type)
					variadic = q
				}
			}
		}

		db = db.Scopes(func(txDB *gorm.DB) *gorm.DB {
			txDB = installSelectAliasSync(txDB)
			txDB = txDB.Where(&whereExpr{bound: bound})

			if len(this.orders) == 0 && !appendPK {
				for _, q := range variadic {
					txDB = q(txDB)
				}
				return txDB
			}

			var existingOrder clause.Expression
			if c, ok := txDB.Statement.Clauses[orderByClauseName]; ok {
				existingOrder = c.Expression
				delete(txDB.Statement.Clauses, orderByClauseName)
			}

			var variadicOrder clause.Expression
			if len(variadic) > 0 {
				for _, q := range variadic {
					txDB = q(txDB)
				}
				if c, ok := txDB.Statement.Clauses[orderByClauseName]; ok {
					variadicOrder = c.Expression
					delete(txDB.Statement.Clauses, orderByClauseName)
				}
			}

			// Install a ClauseBuilder on ORDER BY so later .Scopes(...) calling Order, Table, or
			// Unscoped all merge cleanly and relation orders render from the final statement.
			txDB.Statement.Clauses[orderByClauseName] = clause.Clause{
				Name:    orderByClauseName,
				Builder: buildOrderByClauseBuilder(existingOrder, variadicOrder, this.orders, appendPK),
			}
			return txDB
		})

		if output == reflect.TypeFor[*gorm.DB]() {
			return []reflect.Value{reflect.ValueOf(db)}
		}

		ret := []reflect.Value{}
		var res *gorm.DB

		switch {
		case multi:
			var t []T
			res = db.Find(&t)
			ret = append(ret, reflect.ValueOf(t))
		case stream:
			var t []T
			res = db.Find(&t)
			s := Stream[T]{}.FromSlice(t)
			ret = append(ret, reflect.ValueOf(s))
		default:
			var t T
			res = db.Take(&t)

			switch {
			case optional:
				var opt Optional[*T]
				if res.Error == nil {
					(&opt).SetValue(&t)
				}
				ret = append(ret, reflect.ValueOf(opt))
			case res.Error == nil:
				ret = append(ret, reflect.ValueOf(&t))
			default:
				ret = append(ret, reflect.Zero(reflect.TypeFor[*T]()))
			}
		}

		if res.Error != nil && (hasError || !errors.Is(res.Error, gorm.ErrRecordNotFound)) {
			err := NewWrappedError("GormError", res.Error)
			tx.SetError(err)
			if appendErr {
				ret = append(ret, reflect.ValueOf(err))
			}
		} else if appendErr {
			ret = append(ret, reflect.Zero(reflect.TypeFor[Error]()))
		}
		return ret
	}
}
