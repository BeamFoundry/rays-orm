package core_test

import (
	"context"
	"database/sql/driver"
	"errors"
	"time"

	sloggorm "github.com/orandin/slog-gorm"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	. "github.com/BeamFoundry/rays-orm/pkg/core"
	. "github.com/BeamFoundry/rays-orm/pkg/util"
	. "github.com/BeamFoundry/rays/pkg/lang"
	. "github.com/BeamFoundry/rays/pkg/testing"
)

//nolint:govet // Test entity
type Country struct {
	ID   uint
	Code string
	Name string
}

//nolint:govet // Test entity
type Company struct {
	ID        uint
	Name      string
	CountryID *uint
	Country   *Country
}

//nolint:govet // Test entity
type PrimaryAddress struct {
	gorm.Model
	CustomerID uint
	City       string
	ZipCode    string
	Country    string
	Label      *string
}

//nolint:govet // Test entity
type Address struct {
	gorm.Model
	CustomerID uint
	City       string
	ZipCode    string
	Country    string
}

//nolint:govet // Test entity
type OrderItem struct {
	ID      uint
	OrderID uint
	Sku     string
	Qty     int
}

//nolint:govet // Test entity
type Order struct {
	ID         uint
	CustomerID uint
	Status     string
	Items      []OrderItem
}

//nolint:govet // Test entity
type Tag struct {
	ID   uint
	Name string
}

type BillingInfo struct {
	ZipCode string
	City    string
}

type Note struct {
	OwnerType string
	Body      string
	ID        uint
	OwnerID   uint
}

type Customer struct {
	gorm.Model
	Name      string
	Code      string `gorm:"column:custom_code"`
	Nickname  *string
	Transient string      `gorm:"-"`
	Billing   BillingInfo `gorm:"embedded;embeddedPrefix:billing_"`
	CompanyID *uint
	Company   *Company
	Address   PrimaryAddress
	Addresses []Address
	Orders    []Order
	Tags      []Tag  `gorm:"many2many:customer_tags;"`
	Notes     []Note `gorm:"polymorphic:Owner;"`
}

//nolint:govet // Test entity
type Employee struct {
	ID           uint
	Name         string
	ManagerID    *uint
	Manager      *Employee
	Subordinates []Employee `gorm:"foreignKey:ManagerID"`
}

//nolint:govet // Test entity
type PrefixedItem struct {
	ID   uint
	Name string
}

//nolint:govet // Test entity
type ShadowedEntity struct {
	ID             uint
	Billing        BillingInfo  `gorm:"embedded;embeddedPrefix:billing_"`
	BillingZipCode string       `gorm:"column:direct_billing_zip"`
	Shipping       *BillingInfo `gorm:"embedded;embeddedPrefix:shipping_"`
}

type ShadowedEntityRepository struct {
	OrmRepository[ShadowedEntity, uint]

	findByBillingZipCode  func(string) *ShadowedEntity
	findByShippingZipCode func(string) *ShadowedEntity
}

type InvalidEntityRepository struct {
	OrmRepository[int, int]

	findByID func(int) *int
}

//nolint:govet // Test entity
type CustomerTag struct {
	CustomerID uint           `gorm:"primaryKey"`
	TagID      uint           `gorm:"primaryKey"`
	DeletedAt  gorm.DeletedAt `gorm:"index"`
}

type PostalBlock struct {
	CountryID *uint
	Country   *Country
}

//nolint:govet // Test entity
type ShipmentCustomer struct {
	ID       uint
	Name     string
	Billing  PostalBlock `gorm:"embedded;embeddedPrefix:billing_"`
	Shipping PostalBlock `gorm:"embedded;embeddedPrefix:shipping_"`
}

type ShipmentCustomerRepository struct {
	OrmRepository[ShipmentCustomer, uint]

	findAnyByBillingCountryCode                                          func(string) []ShipmentCustomer
	findAnyByShippingCountryCode                                         func(string) []ShipmentCustomer
	findAnyByBillingCountryCodeAndShippingCountryCode                    func(string, string) []ShipmentCustomer
	findAnyByBillingCountryCodeAndBillingCountryName                     func(string, string) []ShipmentCustomer
	findAllByNameLikeOrderByBillingCountryCodeAscShippingCountryCodeDesc func(string) []ShipmentCustomer
}

type OverlapEntity struct {
	Name    string
	NameAsc string
	NameIs  string
	ID      uint
}

type OverlapEntityRepository struct {
	OrmRepository[OverlapEntity, uint]

	findBadByNameOrderByNameAscNameAscNameAscNameAscInvalid func(string) []OverlapEntity
	findBadByNameIsAndNameIsAndInvalid                      func(string, string) []OverlapEntity
}

type tenantNamingStrategy struct {
	schema.NamingStrategy
}

func (t tenantNamingStrategy) ColumnName(table, column string) string {
	if column == "Name" {
		return "col_name"
	}
	return t.NamingStrategy.ColumnName(table, column)
}

type staticDBTransactional struct {
	db *gorm.DB
}

func (s *staticDBTransactional) Start() Error    { return nil }
func (s *staticDBTransactional) Commit() Error   { return nil }
func (s *staticDBTransactional) Rollback() Error { return nil }
func (s *staticDBTransactional) End()            {}
func (s *staticDBTransactional) SetError(Error)  {}
func (s *staticDBTransactional) Error() Error    { return nil }
func (s *staticDBTransactional) Get() *gorm.DB   { return s.db }

type TenantCustomerRepository struct {
	OrmRepository[Customer, uint]

	tenantTx                                       GormTransactional
	findAnyByNameAndAddressesZipCodeOrderByNameAsc func(string, string) []Customer
}

var _ GormTransactionalResolver = &TenantCustomerRepository{}

func (this *TenantCustomerRepository) GormTransactional(_ context.Context) GormTransactional {
	return this.tenantTx
}

// FlagDeletedAt mimics gorm.io/plugin/soft_delete's active-flag QueryClausesInterface.
type FlagDeletedAt uint

type flagSoftDeleteClause struct {
	field *schema.Field
}

func (f flagSoftDeleteClause) Name() string               { return "" }
func (f flagSoftDeleteClause) Build(clause.Builder)       {}
func (f flagSoftDeleteClause) MergeClause(*clause.Clause) {}

func (f flagSoftDeleteClause) ModifyStatement(stmt *gorm.Statement) {
	if !stmt.Unscoped {
		stmt.AddClause(clause.Where{Exprs: []clause.Expression{
			clause.Eq{Column: clause.Column{Table: clause.CurrentTable, Name: f.field.DBName}, Value: uint(0)},
		}})
	}
}

func (FlagDeletedAt) QueryClauses(f *schema.Field) []clause.Interface {
	return []clause.Interface{flagSoftDeleteClause{field: f}}
}

type FlagAnimal struct {
	Name        string
	ID          uint
	FlagOwnerID uint
	IsDel       FlagDeletedAt
}

type FlagProfile struct {
	Label       string
	ID          uint
	FlagOwnerID uint
	IsDel       FlagDeletedAt
}

//nolint:govet // Test entity
type FlagOwner struct {
	ID          uint
	Name        string
	FlagProfile FlagProfile
	FlagAnimals []FlagAnimal
}

type FlagOwnerRepository struct {
	OrmRepository[FlagOwner, uint]

	findAnyByFlagAnimalsIsNotNull                 func(...OrmQueryFunc) []FlagOwner
	findAllByNameLikeOrderByFlagProfileLabelAsc   func(string, ...OrmQueryFunc) []FlagOwner
	queryAllByNameLikeOrderByFlagProfileLabelAsc  func(string, ...OrmQueryFunc) *gorm.DB
	findFirstByNameLikeOrderByFlagProfileLabelAsc func(string, ...OrmQueryFunc) *FlagOwner
}

type ValidatedCode string

func (c ValidatedCode) Value() (driver.Value, error) {
	if c == "INVALID" {
		return nil, errors.New("invalid code value")
	}
	return string(c), nil
}

type ValuerEntity struct {
	Code *ValidatedCode
	ID   uint
}

type ValuerEntityRepository struct {
	OrmRepository[ValuerEntity, uint]

	findAnyByCode    func(ValidatedCode) ([]ValuerEntity, Error)
	findAnyByCodeNot func(ValidatedCode) ([]ValuerEntity, Error)
}

type HomeAddr struct {
	ZipCode string
}

type WorkAddr struct {
	ZipCode string
}

type PrefixedEmbedPerson struct {
	gorm.Model
	HomeAddr `gorm:"embedded;embeddedPrefix:home_"`
	WorkAddr `gorm:"embedded;embeddedPrefix:work_"`
}

type PrefixedEmbedPersonRepository struct {
	OrmRepository[PrefixedEmbedPerson, uint]

	findByID              func(uint) *PrefixedEmbedPerson
	findByHomeAddrZipCode func(string) *PrefixedEmbedPerson
	findByWorkAddrZipCode func(string) *PrefixedEmbedPerson
}

type CustomerRepository struct {
	OrmRepository[Customer, uint]

	// 1-to-1 HasOne (Address)
	findAnyByAddressZipCode         func(string, ...OrmQueryFunc) []Customer
	findByAddressZipCode            func(string) *Customer
	findOneByAddressZipCode         func(string) Optional[*Customer]
	findAnyByAddressZipCodeIn       func([]string) []Customer
	findAnyByAddressZipCodeNotIn    func([]string) []Customer
	findAnyByAddressZipCodeLike     func(string) []Customer
	findAnyByAddressZipCodeNotLike  func(string) []Customer
	findAnyByAddressZipCodeNot      func(string) []Customer
	findAnyByAddressLabelIsNull     func() []Customer
	findAnyByAddressLabelIsNotNull  func() []Customer
	findAnyByAddressLabelNotIn      func([]string) []Customer
	queryAnyByAddressLabelIsNotNull func() *gorm.DB
	queryAnyByAddressZipCodeNotIn   func([]string) *gorm.DB
	findAnyByAddressIsNull          func() []Customer
	findAnyByAddressIsNotNull       func() []Customer

	// 1-to-1 BelongsTo (Company) + prefix disambiguation (CompanyID vs Company)
	findAnyByCompanyName   func(string) []Customer
	findAnyByCompanyIsNull func() []Customer
	findAnyByCompanyID     func(uint) []Customer

	// 1-to-many HasMany (Addresses) + Spring JPA And/Or semantics
	findAnyByAddressesZipCode                                   func(string, ...OrmQueryFunc) []Customer
	queryAnyByAddressesZipCode                                  func(string) *gorm.DB
	findAnyByAddressesZipCodeIn                                 func([]string, ...OrmQueryFunc) []Customer
	findAnyByAddressesCityAndAddressesZipCode                   func(string, string) []Customer
	findAnyByAddressesCityOrAddressesZipCode                    func(string, string) []Customer
	findAnyByAddressesCityAndAddressesZipCodeOrAddressesCountry func(string, string, string) []Customer
	findAnyByNameOrAddressesZipCode                             func(string, string) []Customer
	findAnyByAddressesIsNull                                    func() []Customer
	findAnyByAddressesIsNotNull                                 func() []Customer

	// Multi-level nested & sibling HasMany (Orders -> Items)
	findAnyByOrdersStatusAndOrdersItemsSku    func(string, string) []Customer
	findAnyByOrdersStatusAndOrdersItemsIsNull func(string) []Customer
	findAnyByAddressesZipCodeAndOrdersStatus  func(string, string) []Customer

	// Many2Many (Tags) & Polymorphic HasMany (Notes)
	findAnyByTagsName   func(string, ...OrmQueryFunc) []Customer
	findAnyByTagsNameIn func([]string) []Customer
	findAnyByTagsIsNull func() []Customer
	findAnyByNotesBody  func(string) []Customer

	// 1-to-1 OrderBy (single, chained, deduplicated, single-row First, variadic & *gorm.DB chaining)
	findAllByNameLikeOrderByNameAsc                          func(string, ...OrmQueryFunc) []Customer
	findAllByNameLikeOrderByAddressZipCodeAsc                func(string, ...OrmQueryFunc) []Customer
	findAllByNameLikeOrderByAddressZipCodeDesc               func(string, ...OrmQueryFunc) []Customer
	findFirstByNameLikeOrderByAddressZipCodeDesc             func(string, ...OrmQueryFunc) *Customer
	queryAllByNameLikeOrderByNameAsc                         func(string) *gorm.DB
	queryAllByNameLikeOrderByAddressZipCodeDesc              func(string) *gorm.DB
	findAllByNameLikeOrderByCompanyCountryCodeAsc            func(string) []Customer
	findAllByNameLikeOrderByAddressCityAscAddressZipCodeDesc func(string) []Customer

	// GORM schema.Parse flat-model improvements
	findByID                func(uint) *Customer
	findByCreatedAtAfter    func(time.Time) []Customer
	findByCode              func(string) *Customer
	findAnyByBillingZipCode func(string) []Customer
	findAnyByNickname       func(string) []Customer
	findAnyByNicknameNotIn  func([]string) []Customer
	findByNickname          func(*string) *Customer

	// Invalid queries that must be rejected at PostConstruct (remain nil)
	findBadByNameOrderByAddressesZipCode func(string) []Customer
	findBadByNameOrderByTagsName         func(string) []Customer
	findBadByTransient                   func(string) []Customer
	findBadByNameOrderBy                 func(string) []Customer
	findBadNoReturnByName                func(string)
	findBy                               func(string) []Customer
	findByNameAnd                        func(string) []Customer
	findBadByNameIsAndFoo                func(string) []Customer
	findBadByAddressIsNullFoo            func() []Customer
	findBadByAddressIsNullAndFoo         func() []Customer
}

type EmployeeRepository struct {
	OrmRepository[Employee, uint]

	findAnyByManagerName        func(string) []Employee
	findAnyByManagerManagerName func(string) []Employee
	findAnyBySubordinatesName   func(string) []Employee
}

type PrefixedItemRepository struct {
	OrmRepository[PrefixedItem, uint]

	findByName func(string) *PrefixedItem
}

func openManagedSQLiteDB(cfg *gorm.Config) *gorm.DB {
	if cfg == nil {
		cfg = &gorm.Config{}
	}
	opened, err := gorm.Open(sqlite.Open("file::memory:"), cfg)
	Expect(err).NotTo(HaveOccurred())
	sqlDB, err := opened.DB()
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(sqlDB.Close)
	return opened
}

type scopeCtxKey string

const scopeTenantCtxKey scopeCtxKey = "scope_tenant"

// OrAndCtxSoftDelete mimics a QueryClausesInterface that emits an OR expression,
// compares CurrentTable columns via AddVar, and reads stmt.Context.
type OrAndCtxSoftDelete uint

type orAndCtxClause struct {
	field *schema.Field
}

func (o orAndCtxClause) Name() string               { return "" }
func (o orAndCtxClause) Build(clause.Builder)       {}
func (o orAndCtxClause) MergeClause(*clause.Clause) {}

func (o orAndCtxClause) ModifyStatement(stmt *gorm.Statement) {
	if stmt.Unscoped {
		return
	}
	// Column-to-column comparison passing clause.Column{Table: CurrentTable} through AddVar:
	stmt.AddClause(clause.Where{Exprs: []clause.Expression{
		clause.Eq{
			Column: clause.Column{Table: clause.CurrentTable, Name: "ver_a"},
			Value:  clause.Column{Table: clause.CurrentTable, Name: "ver_b"},
		},
	}})
	// OR predicate: is_del = 0 OR is_del IS NULL (must be parenthesized inside child correlation!)
	stmt.AddClause(clause.Where{Exprs: []clause.Expression{
		clause.Or(
			clause.Eq{Column: clause.Column{Table: clause.CurrentTable, Name: o.field.DBName}, Value: uint(0)},
			clause.Eq{Column: clause.Column{Table: clause.CurrentTable, Name: o.field.DBName}, Value: nil},
		),
	}})
	// Optional context filter read from stmt.Context:
	if stmt.Context != nil {
		if tenant, ok := stmt.Context.Value(scopeTenantCtxKey).(string); ok && tenant != "" {
			stmt.AddClause(clause.Where{Exprs: []clause.Expression{
				clause.Eq{Column: clause.Column{Table: clause.CurrentTable, Name: "tenant"}, Value: tenant},
			}})
		}
	}
}

func (OrAndCtxSoftDelete) QueryClauses(f *schema.Field) []clause.Interface {
	return []clause.Interface{orAndCtxClause{field: f}}
}

//nolint:govet // Test entity
type CtxChild struct {
	ID          uint
	CtxParentID uint
	Label       string
	Tenant      string
	VerA        int
	VerB        int
	IsDel       *OrAndCtxSoftDelete
}

//nolint:govet // Test entity
type CtxParent struct {
	ID       uint
	Name     string
	Child    CtxChild
	Children []CtxChild
}

type CtxParentRepository struct {
	OrmRepository[CtxParent, uint]

	findAnyByChildrenIsNotNull             func(...OrmQueryFunc) []CtxParent
	queryAllByNameLikeOrderByChildLabelAsc func(string) *gorm.DB
}

//nolint:govet // Test entity
type NestedOverlapNode struct {
	ID   uint
	Name string
	AID  *uint
	AAID *uint
	A    *NestedOverlapNode `gorm:"foreignKey:AID"`
	AA   *NestedOverlapNode `gorm:"foreignKey:AAID"`
}

type NestedOverlapNodeRepository struct {
	OrmRepository[NestedOverlapNode, uint]

	findBadByAAANonExistent        func(string) []NestedOverlapNode
	findBadByNameOrderByAAAInvalid func(string) []NestedOverlapNode
}

type customFKNamer struct {
	schema.NamingStrategy
}

func (c customFKNamer) ColumnName(table, column string) string {
	if column == "ParentRef" {
		return "parent_key"
	}
	return c.NamingStrategy.ColumnName(table, column)
}

type PartialFKChild struct {
	Name      string
	ID        uint
	ParentRef uint
}

//nolint:govet // Test entity
type PartialSchemaEntity struct {
	ID       uint
	Name     string
	Child    PartialFKChild   `gorm:"foreignKey:parent_key"`
	Children []PartialFKChild `gorm:"foreignKey:parent_key"`
	Labels   []Tag            `gorm:"many2many:partial_labels;"`
}

type PartialSchemaEntityRepository struct {
	OrmRepository[PartialSchemaEntity, uint]

	findByName                           func(string) *PartialSchemaEntity
	findByChildName                      func(string) *PartialSchemaEntity
	findWithErrorByChildName             func(string) (*PartialSchemaEntity, Error)
	findAllByNameLikeOrderByChildNameAsc func(string) ([]PartialSchemaEntity, Error)
	findAnyByChildrenName                func(string) []PartialSchemaEntity
	findAnyByLabelsName                  func(string) []PartialSchemaEntity
	findBadByNameOrderByChildrenName     func(string) []PartialSchemaEntity
}

type CompositePKItem struct {
	Code     string `gorm:"primaryKey"`
	Name     string
	TenantID uint `gorm:"primaryKey"`
}

type CompositePKItemRepository struct {
	OrmRepository[CompositePKItem, uint]

	findByName func(string) *CompositePKItem
}

type ChildStatus struct {
	ChildCode string `gorm:"primaryKey"`
	Active    bool
}

// JoinAndPKClause adds a clause.From JOIN against child_statuses AND filters using clause.PrimaryColumn.
type JoinAndPKTag uint

type joinAndPKClause struct{}

func (joinAndPKClause) Name() string               { return "" }
func (joinAndPKClause) Build(clause.Builder)       {}
func (joinAndPKClause) MergeClause(*clause.Clause) {}

func (joinAndPKClause) ModifyStatement(stmt *gorm.Statement) {
	if stmt.Unscoped {
		return
	}
	stmt.AddClause(clause.From{
		Joins: []clause.Join{{
			Type:  clause.InnerJoin,
			Table: clause.Table{Name: "child_statuses", Alias: "cs"},
			ON: clause.Where{Exprs: []clause.Expression{
				clause.Eq{
					Column: clause.Column{Table: "cs", Name: "child_code"},
					Value:  clause.PrimaryColumn,
				},
			}},
		}},
	})
	stmt.AddClause(clause.Where{Exprs: []clause.Expression{
		clause.Eq{Column: clause.Column{Table: "cs", Name: "active"}, Value: true},
		clause.Neq{Column: clause.PrimaryColumn, Value: "EXCLUDED"},
	}})
}

func (JoinAndPKTag) QueryClauses(*schema.Field) []clause.Interface {
	return []clause.Interface{joinAndPKClause{}}
}

type CustomPKLeaf struct {
	Code            string `gorm:"primaryKey"`
	CustomPKChildID string
	Label           string
	RowID           int64 `gorm:"column:rowid;->;-:migration"`
	Filter          JoinAndPKTag
}

type CustomPKTag struct {
	Code   string `gorm:"primaryKey"`
	Name   string
	Filter JoinAndPKTag
}

type CustomPKParentTag struct {
	Code             string `gorm:"primaryKey"`
	CustomPKTagCode  string
	CustomPKParentID uint
	Filter           JoinAndPKTag
}

//nolint:govet // Test entity
type CustomPKChild struct {
	Code           string `gorm:"primaryKey"`
	CustomPKParent uint
	Label          string
	Filter         JoinAndPKTag
	Leaf           CustomPKLeaf `gorm:"foreignKey:CustomPKChildID;references:Code"`
}

//nolint:govet // Test entity
type CustomPKParent struct {
	ID       uint
	Name     string
	Child    CustomPKChild   `gorm:"foreignKey:CustomPKParent"`
	Children []CustomPKChild `gorm:"foreignKey:CustomPKParent"`
	Tags     []CustomPKTag   `gorm:"many2many:custom_pk_parent_tags;"`
}

type CustomPKParentRepository struct {
	OrmRepository[CustomPKParent, uint]

	findAnyByChildrenIsNotNull                func(...OrmQueryFunc) []CustomPKParent
	findAnyByTagsName                         func(string, ...OrmQueryFunc) []CustomPKParent
	findAllByNameLikeOrderByChildLabelAsc     func(string) []CustomPKParent
	findAllByNameLikeOrderByChildLeafLabelAsc func(string) []CustomPKParent
	findAllByNameLikeOrderByChildLeafRowIDAsc func(string) []CustomPKParent
}

func ptrStr(s string) *string {
	return &s
}

var _ = Describe("Relationship & Schema-Backed Queries", func() {
	var (
		db           *gorm.DB
		customerRepo *CustomerRepository
		employeeRepo *EmployeeRepository

		alice *Customer
		bob   *Customer
		carol *Customer
		dave  *Customer
	)

	BeforeEach(func() {
		GetContainer().Reset()

		db = openManagedSQLiteDB(&gorm.Config{
			Logger: sloggorm.New(
				sloggorm.WithHandler(GetLogger().Handler()),
			),
		})
		Expect(db.AutoMigrate(
			&Country{},
			&Company{},
			&Customer{},
			&PrimaryAddress{},
			&Address{},
			&Order{},
			&OrderItem{},
			&Tag{},
			&Note{},
			&Employee{},
		)).NotTo(HaveOccurred())

		customerRepo = &CustomerRepository{}
		employeeRepo = &EmployeeRepository{}
		AddBeamFor(db)
		AddBeamFor(customerRepo)
		AddBeamFor(employeeRepo)
		GetContainer().EnableScanning()
		Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

		// Seed reference data
		fr := Country{Code: "FR", Name: "France"}
		de := Country{Code: "DE", Name: "Germany"}
		Expect(db.Create(&fr).Error).NotTo(HaveOccurred())
		Expect(db.Create(&de).Error).NotTo(HaveOccurred())

		acme := Company{Name: "Acme", CountryID: &fr.ID}
		globex := Company{Name: "Globex", CountryID: &de.ID}
		Expect(db.Create(&acme).Error).NotTo(HaveOccurred())
		Expect(db.Create(&globex).Error).NotTo(HaveOccurred())

		tagVIP := Tag{Name: "vip"}
		tagBeta := Tag{Name: "beta"}
		tagLegacy := Tag{Name: "legacy"}
		Expect(db.Create(&tagVIP).Error).NotTo(HaveOccurred())
		Expect(db.Create(&tagBeta).Error).NotTo(HaveOccurred())
		Expect(db.Create(&tagLegacy).Error).NotTo(HaveOccurred())

		// Alice:
		// - Company: Acme (FR)
		// - PrimaryAddress: Paris 75001 (Label: "home")
		// - Addresses: [{Paris, 75001, FR}, {Lyon, 69001, FR}, {Paris, 75001, FR}] (duplicate match test!)
		// - Orders: [{PAID, [SKU-A, SKU-B]}, {OPEN, []}]
		// - Tags: [vip, beta]
		alice = &Customer{
			Name:      "Alice",
			Code:      "C-ALICE",
			Nickname:  ptrStr("ali"),
			Transient: "ignored",
			Billing:   BillingInfo{ZipCode: "B-100", City: "Paris"},
			CompanyID: &acme.ID,
			Address:   PrimaryAddress{City: "Paris", ZipCode: "75001", Country: "FR", Label: ptrStr("home")},
			Addresses: []Address{
				{City: "Paris", ZipCode: "75001", Country: "FR"},
				{City: "Lyon", ZipCode: "69001", Country: "FR"},
				{City: "Paris", ZipCode: "75001", Country: "FR"},
			},
			Orders: []Order{
				{Status: "PAID", Items: []OrderItem{{Sku: "SKU-A", Qty: 2}, {Sku: "SKU-B", Qty: 1}}},
				{Status: "OPEN"},
			},
			Tags: []Tag{tagVIP, tagBeta},
			Notes: []Note{
				{Body: "priority"},
			},
		}
		Expect(db.Create(alice).Error).NotTo(HaveOccurred())

		// Bob:
		// - Company: Globex (DE)
		// - PrimaryAddress: Berlin 10115 (Label: nil)
		// - Addresses: [{Paris, 75002, FR}, {Lyon, 75001, FR}] -> has Paris AND has 75001, but on DIFFERENT rows!
		// - Orders: [{PAID, [SKU-B]}, {CANCELED, [SKU-A]}] -> PAID and SKU-A on DIFFERENT orders!
		// - Tags: [beta, legacy]
		bob = &Customer{
			Name:      "Bob",
			Code:      "C-BOB",
			Billing:   BillingInfo{ZipCode: "B-200", City: "Berlin"},
			CompanyID: &globex.ID,
			Address:   PrimaryAddress{City: "Berlin", ZipCode: "10115", Country: "DE"},
			Addresses: []Address{
				{City: "Paris", ZipCode: "75002", Country: "FR"},
				{City: "Lyon", ZipCode: "75001", Country: "FR"},
			},
			Orders: []Order{
				{Status: "PAID", Items: []OrderItem{{Sku: "SKU-B", Qty: 1}}},
				{Status: "CANCELED", Items: []OrderItem{{Sku: "SKU-A", Qty: 3}}},
			},
			Tags: []Tag{tagBeta, tagLegacy},
		}
		Expect(db.Create(bob).Error).NotTo(HaveOccurred())

		// Carol:
		// - Company: Acme (FR)
		// - PrimaryAddress: Paris 75008
		// - Addresses: [{Munich, 80331, DE}]
		// - Orders: none
		// - Tags: none
		carol = &Customer{
			Name:      "Carol",
			Code:      "C-CAROL",
			Billing:   BillingInfo{ZipCode: "B-300", City: "Munich"},
			CompanyID: &acme.ID,
			Address:   PrimaryAddress{City: "Paris", ZipCode: "75008", Country: "FR", Label: ptrStr("work")},
			Addresses: []Address{
				{City: "Munich", ZipCode: "80331", Country: "DE"},
			},
		}
		Expect(db.Create(carol).Error).NotTo(HaveOccurred())

		// Dave:
		// - No Company, no PrimaryAddress, no Addresses, no Orders, no Tags
		dave = &Customer{
			Name:    "Dave",
			Code:    "C-DAVE",
			Billing: BillingInfo{ZipCode: "B-400", City: "Nice"},
		}
		Expect(db.Create(dave).Error).NotTo(HaveOccurred())
	})

	Context("1-to-1 HasOne relationships", func() {
		It("filters on HasOne fields with all operators", func() {
			Expect(customerRepo.findAnyByAddressZipCode("75001")).To(HaveLen(1))
			Expect(customerRepo.findByAddressZipCode("75001").Name).To(Equal("Alice"))

			opt := customerRepo.findOneByAddressZipCode("10115")
			c, ok := opt.Get()
			Expect(ok).To(BeTrue())
			Expect(c.Name).To(Equal("Bob"))

			Expect(customerRepo.findAnyByAddressZipCodeIn([]string{"75001", "10115"})).To(HaveLen(2))
			Expect(customerRepo.findAnyByAddressZipCodeNotIn([]string{"75001", "10115"})).To(HaveLen(1))
			Expect(customerRepo.findAnyByAddressZipCodeLike("750%")).To(HaveLen(2))
			Expect(customerRepo.findAnyByAddressZipCodeNotLike("750%")).To(HaveLen(1))
			Expect(customerRepo.findAnyByAddressZipCodeNot("75001")).To(HaveLen(2))

			// Nullability on a related column
			Expect(customerRepo.findAnyByAddressLabelIsNull()).To(HaveLen(1))
			Expect(customerRepo.findAnyByAddressLabelIsNull()[0].Name).To(Equal("Bob"))
			Expect(customerRepo.findAnyByAddressLabelIsNotNull()).To(HaveLen(2))

			// Nullability on the relationship itself (NOT EXISTS / EXISTS)
			noAddr := customerRepo.findAnyByAddressIsNull()
			Expect(noAddr).To(HaveLen(1))
			Expect(noAddr[0].Name).To(Equal("Dave"))

			hasAddr := customerRepo.findAnyByAddressIsNotNull()
			Expect(hasAddr).To(HaveLen(3))
		})

		It("does not preload by default and supports explicit WithPreload", func() {
			withoutPreload := customerRepo.findAnyByAddressZipCode("75001")
			Expect(withoutPreload).To(HaveLen(1))
			Expect(withoutPreload[0].Address.ID).To(BeZero())

			withPreload := customerRepo.findAnyByAddressZipCode("75001", WithPreload("Address"))
			Expect(withPreload).To(HaveLen(1))
			Expect(withPreload[0].Address.ZipCode).To(Equal("75001"))
		})
	})

	Context("1-to-1 BelongsTo relationships", func() {
		It("filters on BelongsTo fields and disambiguates CompanyID vs Company", func() {
			acmeCustomers := customerRepo.findAnyByCompanyName("Acme")
			Expect(acmeCustomers).To(HaveLen(2))

			noCompany := customerRepo.findAnyByCompanyIsNull()
			Expect(noCompany).To(HaveLen(1))
			Expect(noCompany[0].Name).To(Equal("Dave"))

			byCompanyID := customerRepo.findAnyByCompanyID(*alice.CompanyID)
			Expect(byCompanyID).To(HaveLen(2))
		})
	})

	Context("1-to-many HasMany relationships and Spring JPA And/Or semantics", func() {
		It("never duplicates parent rows even when multiple child rows match", func() {
			// Alice has two {Paris, 75001} rows AND one {Lyon, 69001} row
			res := customerRepo.findAnyByAddressesZipCode("75001")
			Expect(res).To(HaveLen(2)) // Alice and Bob, each once

			inRes := customerRepo.findAnyByAddressesZipCodeIn([]string{"75001", "69001", "75002"})
			Expect(inRes).To(HaveLen(2)) // Still Alice and Bob once each!

			// Pagination works cleanly without duplicate parent rows (with stable unique ordering)
			page1 := customerRepo.findAnyByAddressesZipCodeIn([]string{"75001", "69001", "75002"}, OrderByAsc("id"), Paginate(1, 1))
			Expect(page1).To(HaveLen(1))
			page2 := customerRepo.findAnyByAddressesZipCodeIn([]string{"75001", "69001", "75002"}, OrderByAsc("id"), Paginate(2, 1))
			Expect(page2).To(HaveLen(1))
			Expect(page1[0].ID).NotTo(Equal(page2[0].ID))
		})

		It("matches the same child record on And and same-or-other child record on Or", func() {
			// And: Alice has {Paris, 75001} on ONE row; Bob has {Paris, 75002} and {Lyon, 75001} on DIFFERENT rows.
			sameRow := customerRepo.findAnyByAddressesCityAndAddressesZipCode("Paris", "75001")
			Expect(sameRow).To(HaveLen(1))
			Expect(sameRow[0].Name).To(Equal("Alice"))

			// Or: matches both Alice and Bob without duplicating either.
			anyRow := customerRepo.findAnyByAddressesCityOrAddressesZipCode("Paris", "75001")
			Expect(anyRow).To(HaveLen(2))

			// DNF precedence: (City='Paris' AND Zip='75001') OR (Country='DE') -> Alice + Carol (NOT Bob!)
			dnf := customerRepo.findAnyByAddressesCityAndAddressesZipCodeOrAddressesCountry("Paris", "75001", "DE")
			Expect(dnf).To(HaveLen(2))
			names := []string{dnf[0].Name, dnf[1].Name}
			Expect(names).To(ConsistOf("Alice", "Carol"))

			// Parent OR HasMany: Dave has 0 addresses and MUST still be returned!
			parentOrRel := customerRepo.findAnyByNameOrAddressesZipCode("Dave", "80331")
			Expect(parentOrRel).To(HaveLen(2))
			Expect([]string{parentOrRel[0].Name, parentOrRel[1].Name}).To(ConsistOf("Dave", "Carol"))

			// Relation nullability
			Expect(customerRepo.findAnyByAddressesIsNull()).To(HaveLen(1))
			Expect(customerRepo.findAnyByAddressesIsNull()[0].Name).To(Equal("Dave"))
			Expect(customerRepo.findAnyByAddressesIsNotNull()).To(HaveLen(3))
		})
	})

	Context("Multi-level nested & sibling HasMany relationships", func() {
		It("matches nested conditions on the same intermediate parent record", func() {
			// Alice has a PAID order containing SKU-A.
			// Bob has a PAID order (SKU-B) and a CANCELED order (SKU-A) -> must NOT match!
			res := customerRepo.findAnyByOrdersStatusAndOrdersItemsSku("PAID", "SKU-A")
			Expect(res).To(HaveLen(1))
			Expect(res[0].Name).To(Equal("Alice"))

			// Alice has an OPEN order with no items.
			openEmpty := customerRepo.findAnyByOrdersStatusAndOrdersItemsIsNull("OPEN")
			Expect(openEmpty).To(HaveLen(1))
			Expect(openEmpty[0].Name).To(Equal("Alice"))

			// Sibling HasMany relations in one AND (no Cartesian duplication).
			both := customerRepo.findAnyByAddressesZipCodeAndOrdersStatus("75001", "PAID")
			Expect(both).To(HaveLen(2))
		})
	})

	Context("Many2Many & Polymorphic relationships", func() {
		It("filters via join table without duplicating parent rows", func() {
			vip := customerRepo.findAnyByTagsName("vip")
			Expect(vip).To(HaveLen(1))
			Expect(vip[0].Name).To(Equal("Alice"))

			// Alice has both vip and beta -> must appear once.
			multi := customerRepo.findAnyByTagsNameIn([]string{"vip", "beta"})
			Expect(multi).To(HaveLen(2))

			noTags := customerRepo.findAnyByTagsIsNull()
			Expect(noTags).To(HaveLen(2))
			Expect([]string{noTags[0].Name, noTags[1].Name}).To(ConsistOf("Carol", "Dave"))
		})

		It("filters on polymorphic associations using the discriminator column", func() {
			// Insert a note with the same OwnerID as Alice but a different OwnerType to verify discriminator filtering
			Expect(db.Create(&Note{OwnerID: alice.ID, OwnerType: "other_models", Body: "other-only"}).Error).NotTo(HaveOccurred())

			matched := customerRepo.findAnyByNotesBody("priority")
			Expect(matched).To(HaveLen(1))
			Expect(matched[0].Name).To(Equal("Alice"))

			Expect(customerRepo.findAnyByNotesBody("other-only")).To(BeEmpty())
		})
	})

	Context("Self-referencing relationships", func() {
		It("aliases inner tables cleanly across single and multi-hop self-joins", func() {
			ceo := Employee{Name: "CEO"}
			Expect(db.Create(&ceo).Error).NotTo(HaveOccurred())

			vp := Employee{Name: "VP", ManagerID: &ceo.ID}
			Expect(db.Create(&vp).Error).NotTo(HaveOccurred())

			eng := Employee{Name: "Engineer", ManagerID: &vp.ID}
			Expect(db.Create(&eng).Error).NotTo(HaveOccurred())

			Expect(employeeRepo.findAnyByManagerName("CEO")).To(HaveLen(1))
			Expect(employeeRepo.findAnyByManagerName("CEO")[0].Name).To(Equal("VP"))

			grandReports := employeeRepo.findAnyByManagerManagerName("CEO")
			Expect(grandReports).To(HaveLen(1))
			Expect(grandReports[0].Name).To(Equal("Engineer"))

			managers := employeeRepo.findAnyBySubordinatesName("Engineer")
			Expect(managers).To(HaveLen(1))
			Expect(managers[0].Name).To(Equal("VP"))
		})
	})

	Context("OrderBy on relationships", func() {
		It("orders by 1-to-1 and chained 1-to-1 relation fields", func() {
			// Bob (10115), Alice (75001), Carol (75008), Dave (NULL)
			desc := customerRepo.findAllByNameLikeOrderByAddressZipCodeDesc("%")
			Expect(desc).To(HaveLen(4))
			Expect(desc[0].Name).To(Equal("Carol"))
			Expect(desc[1].Name).To(Equal("Alice"))
			Expect(desc[2].Name).To(Equal("Bob"))

			// Single-row First(&t) with 1-to-1 OrderBy
			first := customerRepo.findFirstByNameLikeOrderByAddressZipCodeDesc("%")
			Expect(first).NotTo(BeNil())
			Expect(first.Name).To(Equal("Carol"))

			// Deduplicated LEFT JOIN when ordering by multiple fields on the same 1-to-1 relation
			multi := customerRepo.findAllByNameLikeOrderByAddressCityAscAddressZipCodeDesc("%")
			Expect(multi).To(HaveLen(4))

			// Chained 1-to-1: Customer -> Company -> Country.Code
			byCountry := customerRepo.findAllByNameLikeOrderByCompanyCountryCodeAsc("%")
			Expect(byCountry).To(HaveLen(4))
			// Non-null companies: Globex (DE) comes before Acme (FR)
			var withCompany []string
			for _, c := range byCountry {
				if c.CompanyID != nil {
					withCompany = append(withCompany, c.Name)
				}
			}
			Expect(withCompany[0]).To(Equal("Bob"))

			// Asc ordering on Address.ZipCode
			asc := customerRepo.findAllByNameLikeOrderByAddressZipCodeAsc("%")
			Expect(asc).To(HaveLen(4))
		})

		It("preserves parent cardinality when HasOne has duplicate foreign keys and survives custom FROM", func() {
			// Insert a second PrimaryAddress for Alice (no DB unique constraint on customer_id)
			Expect(db.Create(&PrimaryAddress{CustomerID: alice.ID, City: "Paris", ZipCode: "99999", Country: "FR"}).Error).NotTo(HaveOccurred())

			// Correlated scalar subquery picks 1 row per parent -> still 4 distinct customers, no duplication!
			desc := customerRepo.findAllByNameLikeOrderByAddressZipCodeDesc("%")
			Expect(desc).To(HaveLen(4))

			page1 := customerRepo.findAllByNameLikeOrderByAddressZipCodeDesc("%", OrderByAsc("id"), Paginate(1, 2))
			page2 := customerRepo.findAllByNameLikeOrderByAddressZipCodeDesc("%", OrderByAsc("id"), Paginate(2, 2))
			Expect(page1).To(HaveLen(2))
			Expect(page2).To(HaveLen(2))
			Expect([]uint{page1[0].ID, page1[1].ID, page2[0].ID, page2[1].ID}).To(ConsistOf(alice.ID, bob.ID, carol.ID, dave.ID))

			// Custom FROM clause in variadic modifier must not break 1-to-1 OrderBy!
			customFrom := func(tx *gorm.DB) *gorm.DB {
				return tx.Clauses(clause.From{Tables: []clause.Table{{Name: "customers"}}})
			}
			withCustomFrom := customerRepo.findAllByNameLikeOrderByAddressZipCodeDesc("%", customFrom)
			Expect(withCustomFrom).To(HaveLen(4))
			Expect(withCustomFrom[0].Name).To(Equal("Carol"))
		})

		It("preserves chained ordering precedence for *gorm.DB return callers", func() {
			// Chained Order("name DESC") takes precedence over deferred OrderByNameAsc
			var chained []Customer
			Expect(customerRepo.queryAllByNameLikeOrderByNameAsc("%").Order("name DESC").Limit(1).Find(&chained).Error).NotTo(HaveOccurred())
			Expect(chained).To(HaveLen(1))
			Expect(chained[0].Name).To(Equal("Dave"))

			// Without chained order, OrderByNameAsc sorts ascending
			var unchained []Customer
			Expect(customerRepo.queryAllByNameLikeOrderByNameAsc("%").Limit(1).Find(&unchained).Error).NotTo(HaveOccurred())
			Expect(unchained).To(HaveLen(1))
			Expect(unchained[0].Name).To(Equal("Alice"))

			// Later GORM Scopes adding ordinary Order merge AFTER generated OrderBy terms
			var mergedDirect []Customer
			Expect(customerRepo.queryAllByNameLikeOrderByNameAsc("%").
				Scopes(func(d *gorm.DB) *gorm.DB { return d.Order("id DESC") }).
				Find(&mergedDirect).Error).NotTo(HaveOccurred())
			Expect(mergedDirect).To(HaveLen(4))
			Expect(mergedDirect[0].Name).To(Equal("Alice"))

			var mergedRel []Customer
			Expect(customerRepo.queryAllByNameLikeOrderByAddressZipCodeDesc("%").
				Scopes(func(d *gorm.DB) *gorm.DB { return d.Order("name ASC") }).
				Find(&mergedRel).Error).NotTo(HaveOccurred())
			Expect(mergedRel).To(HaveLen(4))
			Expect(mergedRel[0].Name).To(Equal("Carol"))
		})

		It("honors Reorder: true in variadic order modifiers while keeping additive orders", func() {
			reorderByNameAsc := func(d *gorm.DB) *gorm.DB {
				return d.Order(clause.OrderByColumn{
					Column:  clause.Column{Name: "name"},
					Reorder: true,
				})
			}

			reordered := customerRepo.findAllByNameLikeOrderByAddressZipCodeDesc("%", reorderByNameAsc)
			Expect(reordered).To(HaveLen(4))
			Expect(reordered[0].Name).To(Equal("Alice"))

			reorderedFirst := customerRepo.findFirstByNameLikeOrderByAddressZipCodeDesc("%", reorderByNameAsc)
			Expect(reorderedFirst).NotTo(BeNil())
			Expect(reorderedFirst.Name).To(Equal("Alice"))

			// Additive variadic order preserves generated AddressZipCodeDesc first.
			additive := customerRepo.findAllByNameLikeOrderByAddressZipCodeDesc("%", OrderByAsc("name"))
			Expect(additive).To(HaveLen(4))
			Expect(additive[0].Name).To(Equal("Carol"))
		})

		It("supports quoted FROM aliases in direct WHERE, relation EXISTS, and OrderBy", func() {
			quotedAs := customerRepo.findAnyByAddressZipCode("75001", WithTable(`customers AS "u"`))
			Expect(quotedAs).To(HaveLen(1))
			Expect(quotedAs[0].Name).To(Equal("Alice"))

			quotedSpace := customerRepo.findAnyByAddressZipCode("75001", WithTable(`"customers" "u"`))
			Expect(quotedSpace).To(HaveLen(1))
			Expect(quotedSpace[0].Name).To(Equal("Alice"))

			directOrderQuoted := customerRepo.findAllByNameLikeOrderByNameAsc("%", WithTable(`customers AS "u"`))
			Expect(directOrderQuoted).To(HaveLen(4))
			Expect(directOrderQuoted[0].Name).To(Equal("Alice"))

			fromClauseAlias := func(d *gorm.DB) *gorm.DB {
				return d.Clauses(clause.From{Tables: []clause.Table{{Name: "customers", Alias: "u"}}})
			}
			relOrderFromAlias := customerRepo.findAllByNameLikeOrderByAddressZipCodeDesc("%", fromClauseAlias)
			Expect(relOrderFromAlias).To(HaveLen(4))
			Expect(relOrderFromAlias[0].Name).To(Equal("Carol"))

			// Quoted alias containing spaces and multi-part quoted qualified table name ("main"."customers" "u")
			spacedFilter := customerRepo.findAnyByAddressZipCode("75001", WithTable(`customers AS "customer rows"`))
			Expect(spacedFilter).To(HaveLen(1))
			Expect(spacedFilter[0].Name).To(Equal("Alice"))

			spacedOrder := customerRepo.findAllByNameLikeOrderByNameAsc("%", WithTable(`customers AS "customer rows"`))
			Expect(spacedOrder).To(HaveLen(4))
			Expect(spacedOrder[0].Name).To(Equal("Alice"))

			qualifiedQuoted := customerRepo.findAnyByAddressZipCode("75001", WithTable(`"main"."customers" "u"`))
			Expect(qualifiedQuoted).To(HaveLen(1))
			Expect(qualifiedQuoted[0].Name).To(Equal("Alice"))

			qualifiedQuotedOrder := customerRepo.findAllByNameLikeOrderByNameAsc("%", WithTable(`"main"."customers" "u"`))
			Expect(qualifiedQuotedOrder).To(HaveLen(4))
			Expect(qualifiedQuotedOrder[0].Name).To(Equal("Alice"))

			// Later .Scopes(...) calling Table("customers AS u") or Unscoped() must apply to final relation OrderBy SQL
			var laterTable []Customer
			Expect(customerRepo.queryAllByNameLikeOrderByAddressZipCodeDesc("%").
				Scopes(func(d *gorm.DB) *gorm.DB { return d.Table("customers AS u") }).
				Find(&laterTable).Error).NotTo(HaveOccurred())
			Expect(laterTable).To(HaveLen(4))
			Expect(laterTable[0].Name).To(Equal("Carol"))

			// Soft-delete Carol's PrimaryAddress and verify a later Unscoped() scope restores Carol to first place
			Expect(db.Where("customer_id = ?", carol.ID).Delete(&PrimaryAddress{}).Error).NotTo(HaveOccurred())
			var laterUnscoped []Customer
			Expect(customerRepo.queryAllByNameLikeOrderByAddressZipCodeDesc("%").
				Scopes(func(d *gorm.DB) *gorm.DB { return d.Unscoped() }).
				Find(&laterUnscoped).Error).NotTo(HaveOccurred())
			Expect(laterUnscoped).To(HaveLen(4))
			Expect(laterUnscoped[0].Name).To(Equal("Carol"))
		})

		It("supports custom soft-delete QueryClausesInterface plugins (e.g. flag-based soft_delete)", func() {
			GetContainer().Reset()

			flagDB := openManagedSQLiteDB(nil)
			Expect(flagDB.AutoMigrate(&FlagOwner{}, &FlagAnimal{}, &FlagProfile{})).NotTo(HaveOccurred())

			repo := &FlagOwnerRepository{}
			AddBeamFor(flagDB)
			AddBeamFor(repo)
			GetContainer().EnableScanning()
			Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

			Expect(flagDB.Create(&FlagOwner{
				Name:        "OnlyDeleted",
				FlagProfile: FlagProfile{Label: "Z-Deleted", IsDel: 1},
				FlagAnimals: []FlagAnimal{{Name: "Ghost", IsDel: 1}},
			}).Error).NotTo(HaveOccurred())
			Expect(flagDB.Create(&FlagOwner{
				Name:        "Active",
				FlagProfile: FlagProfile{Label: "A-Active", IsDel: 0},
				FlagAnimals: []FlagAnimal{{Name: "Rex", IsDel: 0}},
			}).Error).NotTo(HaveOccurred())
			Expect(flagDB.Create(&FlagOwner{
				Name:        "ActiveB",
				FlagProfile: FlagProfile{Label: "A-Active", IsDel: 0},
				FlagAnimals: []FlagAnimal{{Name: "Spot", IsDel: 0}},
			}).Error).NotTo(HaveOccurred())

			// Scoped query excludes owner whose only animal is flag-deleted.
			scoped := repo.findAnyByFlagAnimalsIsNotNull()
			Expect(scoped).To(HaveLen(2))

			// Unscoped query includes all owners.
			unscoped := repo.findAnyByFlagAnimalsIsNotNull(WithUnscoped())
			Expect(unscoped).To(HaveLen(3))

			// Relation OrderBy with parameterized soft-delete clause (is_del = 0) stays intact when a later scope adds Order.
			ordered := repo.findAllByNameLikeOrderByFlagProfileLabelAsc("%", OrderByAsc("id"))
			Expect(ordered).To(HaveLen(3))

			var laterAdditive []FlagOwner
			Expect(repo.queryAllByNameLikeOrderByFlagProfileLabelAsc("%").
				Scopes(func(d *gorm.DB) *gorm.DB { return d.Order("name DESC") }).
				Find(&laterAdditive).Error).NotTo(HaveOccurred())
			Expect(laterAdditive).To(HaveLen(3))
			// NULL (OnlyDeleted) sorts first in SQLite ASC, then A-Active ties broken by name DESC -> ActiveB before Active!
			Expect(laterAdditive[0].Name).To(Equal("OnlyDeleted"))
			Expect(laterAdditive[1].Name).To(Equal("ActiveB"))
			Expect(laterAdditive[2].Name).To(Equal("Active"))

			// Later scope with explicit Reorder: true (even mid-slice after an earlier column) replaces prior and generated orders.
			var laterReorder []FlagOwner
			Expect(repo.queryAllByNameLikeOrderByFlagProfileLabelAsc("%").
				Scopes(func(d *gorm.DB) *gorm.DB {
					return d.Clauses(clause.OrderBy{Columns: []clause.OrderByColumn{
						{Column: clause.Column{Name: "id"}, Desc: true},
						{Column: clause.Column{Name: "name"}, Reorder: true},
					}})
				}).
				Find(&laterReorder).Error).NotTo(HaveOccurred())
			Expect(laterReorder).To(HaveLen(3))
			Expect(laterReorder[0].Name).To(Equal("Active"))
			Expect(laterReorder[1].Name).To(Equal("ActiveB"))
			Expect(laterReorder[2].Name).To(Equal("OnlyDeleted"))

			var withExisting []FlagOwner
			Expect(repo.queryAllByNameLikeOrderByFlagProfileLabelAsc("%").Order("name ASC").Find(&withExisting).Error).NotTo(HaveOccurred())
			Expect(withExisting).To(HaveLen(3))
			Expect(withExisting[0].Name).To(Equal("Active"))

			first := repo.findFirstByNameLikeOrderByFlagProfileLabelAsc("%")
			Expect(first).NotTo(BeNil())
		})

		It("preserves driver.Valuer conversion errors on Is and Not predicates", func() {
			GetContainer().Reset()

			valDB := openManagedSQLiteDB(nil)
			Expect(valDB.AutoMigrate(&ValuerEntity{})).NotTo(HaveOccurred())

			repo := &ValuerEntityRepository{}
			AddBeamFor(valDB)
			AddBeamFor(repo)
			GetContainer().EnableScanning()
			Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

			validCode := ValidatedCode("OK")
			Expect(valDB.Create(&ValuerEntity{Code: &validCode}).Error).NotTo(HaveOccurred())
			Expect(valDB.Create(&ValuerEntity{Code: nil}).Error).NotTo(HaveOccurred())

			rows, queryErr := repo.findAnyByCode("OK")
			Expect(queryErr).NotTo(HaveOccurred())
			Expect(rows).To(HaveLen(1))

			// Invalid driver.Valuer must report an error rather than silently rewriting to IS NULL / IS NOT NULL.
			_, eqErr := repo.findAnyByCode("INVALID")
			Expect(eqErr).To(HaveOccurred())

			_, neqErr := repo.findAnyByCodeNot("INVALID")
			Expect(neqErr).To(HaveOccurred())
		})

		It("keeps qualified names for anonymous embedded structs with embeddedPrefix while preserving gorm.Model shorthand", func() {
			GetContainer().Reset()

			prefDB := openManagedSQLiteDB(nil)
			Expect(prefDB.AutoMigrate(&PrefixedEmbedPerson{})).NotTo(HaveOccurred())

			repo := &PrefixedEmbedPersonRepository{}
			AddBeamFor(prefDB)
			AddBeamFor(repo)
			GetContainer().EnableScanning()
			Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

			p := &PrefixedEmbedPerson{
				HomeAddr: HomeAddr{ZipCode: "75001"},
				WorkAddr: WorkAddr{ZipCode: "69001"},
			}
			Expect(prefDB.Create(p).Error).NotTo(HaveOccurred())

			Expect(repo.findByID(p.ID)).NotTo(BeNil())
			Expect(repo.findByHomeAddrZipCode("75001")).NotTo(BeNil())
			Expect(repo.findByWorkAddrZipCode("69001")).NotTo(BeNil())
			Expect(repo.findByHomeAddrZipCode("69001")).To(BeNil())
		})

		It("rejects OrderBy on to-many relationships at PostConstruct", func() {
			Expect(customerRepo.findBadByNameOrderByAddressesZipCode).To(BeNil())
			Expect(customerRepo.findBadByNameOrderByTagsName).To(BeNil())
		})
	})

	Context("Soft deletes on related models", func() {
		It("excludes soft-deleted child records unless WithUnscoped or .Unscoped() is used", func() {
			// Soft-delete Carol's only address (80331)
			Expect(db.Where("zip_code = ?", "80331").Delete(&Address{}).Error).NotTo(HaveOccurred())

			Expect(customerRepo.findAnyByAddressesZipCode("80331")).To(BeEmpty())

			// Passing WithUnscoped() via variadic OrmQueryFunc
			unscopedRes := customerRepo.findAnyByAddressesZipCode("80331", WithUnscoped())
			Expect(unscopedRes).To(HaveLen(1))
			Expect(unscopedRes[0].Name).To(Equal("Carol"))

			// Chaining .Unscoped() on returned *gorm.DB
			var chained []Customer
			Expect(customerRepo.queryAnyByAddressesZipCode("80331").Unscoped().Find(&chained).Error).NotTo(HaveOccurred())
			Expect(chained).To(HaveLen(1))
			Expect(chained[0].Name).To(Equal("Carol"))
		})
	})

	Context("GORM schema.Parse flat-model improvements", func() {
		It("supports gorm.Model embedded fields, custom column tags, embeddedPrefix, pointer fields, and ignores gorm:'-'", func() {
			// Embedded gorm.Model fields (ID, CreatedAt)
			found := customerRepo.findByID(alice.ID)
			Expect(found).NotTo(BeNil())
			Expect(found.Name).To(Equal("Alice"))

			recent := customerRepo.findByCreatedAtAfter(time.Now().Add(-time.Hour))
			Expect(recent).To(HaveLen(4))

			// Custom gorm:"column:custom_code" tag
			byCode := customerRepo.findByCode("C-BOB")
			Expect(byCode).NotTo(BeNil())
			Expect(byCode.Name).To(Equal("Bob"))

			// Embedded struct with embeddedPrefix (flat column billing_zip_code)
			byBilling := customerRepo.findAnyByBillingZipCode("B-100")
			Expect(byBilling).To(HaveLen(1))
			Expect(byBilling[0].Name).To(Equal("Alice"))

			// Nullable pointer field accepts both value and pointer signatures
			Expect(customerRepo.findAnyByNickname("ali")).To(HaveLen(1))
			Expect(customerRepo.findByNickname(ptrStr("ali")).Name).To(Equal("Alice"))

			// Ignored gorm:"-" fields and invalid signatures rejected at PostConstruct
			Expect(customerRepo.findBadByTransient).To(BeNil())
			Expect(customerRepo.findBadByNameOrderBy).To(BeNil())
			Expect(customerRepo.findBadNoReturnByName).To(BeNil())
			Expect(customerRepo.findBy).To(BeNil())
			Expect(customerRepo.findByNameAnd).To(BeNil())
			Expect(customerRepo.findBadByNameIsAndFoo).To(BeNil())
			Expect(customerRepo.findBadByAddressIsNullFoo).To(BeNil())
			Expect(customerRepo.findBadByAddressIsNullAndFoo).To(BeNil())
		})

		It("handles embedded pointer structs, direct-field shadowing, and invalid entity schema errors", func() {
			GetContainer().Reset()

			localDB := openManagedSQLiteDB(nil)
			Expect(localDB.AutoMigrate(&ShadowedEntity{})).NotTo(HaveOccurred())

			shadowRepo := &ShadowedEntityRepository{}
			AddBeamFor(localDB)
			AddBeamFor(shadowRepo)
			GetContainer().EnableScanning()
			Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

			Expect(localDB.Create(&ShadowedEntity{
				Billing:        BillingInfo{ZipCode: "EMB-1"},
				BillingZipCode: "DIR-1",
				Shipping:       &BillingInfo{ZipCode: "SHIP-1"},
			}).Error).NotTo(HaveOccurred())

			// Direct field takes precedence over deeper embedded field with same match name.
			Expect(shadowRepo.findByBillingZipCode("DIR-1")).NotTo(BeNil())
			Expect(shadowRepo.findByBillingZipCode("EMB-1")).To(BeNil())

			// Embedded pointer struct field resolves properly.
			Expect(shadowRepo.findByShippingZipCode("SHIP-1")).NotTo(BeNil())

			// Repository with nil transactionManager and non-struct entity exercises default namer fallback & schema error path.
			invalidRepo := &InvalidEntityRepository{}
			Expect(invalidRepo.PostConstruct(invalidRepo)).NotTo(HaveOccurred())
			Expect(invalidRepo.findByID).To(BeNil())
		})

		It("honors custom NamingStrategy table prefixes", func() {
			GetContainer().Reset()

			prefixedDB := openManagedSQLiteDB(&gorm.Config{
				NamingStrategy: schema.NamingStrategy{TablePrefix: "app_"},
			})
			Expect(prefixedDB.AutoMigrate(&PrefixedItem{})).NotTo(HaveOccurred())

			repo := &PrefixedItemRepository{}
			AddBeamFor(prefixedDB)
			AddBeamFor(repo)
			GetContainer().EnableScanning()
			Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

			_, saveErr := repo.Save(&PrefixedItem{Name: "widget"})
			Expect(saveErr).NotTo(HaveOccurred())

			item := repo.findByName("widget")
			Expect(item).NotTo(BeNil())
			Expect(item.Name).To(Equal("widget"))
		})

		It("generates standard SQL for IS NOT NULL, NOT IN, and EXISTS", func() {
			var rows []Customer
			stmtExists := customerRepo.queryAnyByAddressesZipCode("75001").Session(&gorm.Session{DryRun: true}).Find(&rows).Statement
			Expect(stmtExists.SQL.String()).To(ContainSubstring("EXISTS (SELECT 1 FROM"))

			stmtIsNotNull := customerRepo.queryAnyByAddressLabelIsNotNull().Session(&gorm.Session{DryRun: true}).Find(&rows).Statement
			Expect(stmtIsNotNull.SQL.String()).To(ContainSubstring("IS NOT NULL"))

			stmtNotIn := customerRepo.queryAnyByAddressZipCodeNotIn([]string{"75001", "10115"}).Session(&gorm.Session{DryRun: true}).Find(&rows).Statement
			Expect(stmtNotIn.SQL.String()).To(ContainSubstring("NOT IN"))
		})

		It("keeps NULL values eligible when NotIn exclusion list is empty", func() {
			// Bob's address has Label == nil; Alice has "home"; Carol has "work"; Dave has NO address.
			// Empty NotIn inside EXISTS keeps Alice, Bob, Carol and still excludes Dave.
			res := customerRepo.findAnyByAddressLabelNotIn([]string{})
			Expect(res).To(HaveLen(3))
			Expect([]string{res[0].Name, res[1].Name, res[2].Name}).To(ConsistOf("Alice", "Bob", "Carol"))

			// Empty NotIn on flat nullable column keeps all 4 customers (including NULL nicknames).
			all := customerRepo.findAnyByNicknameNotIn([]string{})
			Expect(all).To(HaveLen(4))
		})

		It("prevents generated subquery aliases from colliding with parent table aliases (case-insensitively)", func() {
			// Parent aliased to _rel_1 / _REL_1: EXISTS must skip _rel_1 and use _rel_2 so only Alice matches.
			matched := customerRepo.findAnyByAddressZipCode("75001", WithTable("customers AS _rel_1"))
			Expect(matched).To(HaveLen(1))
			Expect(matched[0].Name).To(Equal("Alice"))

			matchedUpper := customerRepo.findAnyByAddressZipCode("75001", WithTable("customers AS _REL_1"))
			Expect(matchedUpper).To(HaveLen(1))
			Expect(matchedUpper[0].Name).To(Equal("Alice"))

			// Parent aliased to _ord_1 / _ORD_1: OrderBy subquery must skip _ord_1 and sort accurately.
			ordered := customerRepo.findAllByNameLikeOrderByAddressZipCodeDesc("%", WithTable("customers AS _ord_1"))
			Expect(ordered).To(HaveLen(4))
			Expect(ordered[0].Name).To(Equal("Carol"))

			orderedUpper := customerRepo.findAllByNameLikeOrderByAddressZipCodeDesc("%", WithTable("customers AS _ORD_1"))
			Expect(orderedUpper).To(HaveLen(4))
			Expect(orderedUpper[0].Name).To(Equal("Carol"))
		})

		It("respects executing DB SetupJoinTable soft-delete metadata", func() {
			GetContainer().Reset()

			jtDB := openManagedSQLiteDB(nil)
			Expect(jtDB.SetupJoinTable(&Customer{}, "Tags", &CustomerTag{})).NotTo(HaveOccurred())
			Expect(jtDB.AutoMigrate(&Country{}, &Company{}, &Customer{}, &PrimaryAddress{}, &Address{}, &Order{}, &OrderItem{}, &Tag{}, &Note{}, &CustomerTag{})).NotTo(HaveOccurred())

			repo := &CustomerRepository{}
			AddBeamFor(jtDB)
			AddBeamFor(repo)
			GetContainer().EnableScanning()
			Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

			vip := Tag{Name: "vip"}
			Expect(jtDB.Create(&vip).Error).NotTo(HaveOccurred())
			cust := Customer{Name: "Alice", Code: "A1", Tags: []Tag{vip}}
			Expect(jtDB.Create(&cust).Error).NotTo(HaveOccurred())

			Expect(repo.findAnyByTagsName("vip")).To(HaveLen(1))

			// Soft-delete the join link in customer_tags
			Expect(jtDB.Where("customer_id = ? AND tag_id = ?", cust.ID, vip.ID).Delete(&CustomerTag{}).Error).NotTo(HaveOccurred())

			Expect(repo.findAnyByTagsName("vip")).To(BeEmpty())
			Expect(repo.findAnyByTagsName("vip", WithUnscoped())).To(HaveLen(1))
		})

		It("uses the executing tenant DB NamingStrategy when routed via GormTransactionalResolver", func() {
			GetContainer().Reset()

			defaultDB := openManagedSQLiteDB(nil)

			tenantDB := openManagedSQLiteDB(&gorm.Config{
				NamingStrategy: tenantNamingStrategy{
					NamingStrategy: schema.NamingStrategy{TablePrefix: "tenant_"},
				},
			})
			Expect(tenantDB.AutoMigrate(&Country{}, &Company{}, &Customer{}, &PrimaryAddress{}, &Address{}, &Order{}, &OrderItem{}, &Tag{}, &Note{})).NotTo(HaveOccurred())

			Expect(tenantDB.Create(&Customer{
				Name:      "TenantAlice",
				Code:      "T-1",
				Addresses: []Address{{City: "Paris", ZipCode: "75001", Country: "FR"}},
			}).Error).NotTo(HaveOccurred())

			repo := &TenantCustomerRepository{
				tenantTx: &staticDBTransactional{db: tenantDB},
			}
			AddBeamFor(defaultDB)
			AddBeamFor(repo)
			GetContainer().EnableScanning()
			Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

			// Queries tenant_customers.col_name and tenant_addresses (neither exists on defaultDB!)
			res := repo.findAnyByNameAndAddressesZipCodeOrderByNameAsc("TenantAlice", "75001")
			Expect(res).To(HaveLen(1))
			Expect(res[0].Name).To(Equal("TenantAlice"))
		})

		It("discovers and keeps separate embedded relationships with the same bare name", func() {
			GetContainer().Reset()

			embDB := openManagedSQLiteDB(nil)
			Expect(embDB.AutoMigrate(&Country{}, &ShipmentCustomer{})).NotTo(HaveOccurred())

			repo := &ShipmentCustomerRepository{}
			AddBeamFor(embDB)
			AddBeamFor(repo)
			GetContainer().EnableScanning()
			Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

			fr := Country{Code: "FR", Name: "France"}
			de := Country{Code: "DE", Name: "Germany"}
			Expect(embDB.Create(&fr).Error).NotTo(HaveOccurred())
			Expect(embDB.Create(&de).Error).NotTo(HaveOccurred())

			Expect(embDB.Create(&ShipmentCustomer{
				Name:     "CrossBorder",
				Billing:  PostalBlock{CountryID: &fr.ID},
				Shipping: PostalBlock{CountryID: &de.ID},
			}).Error).NotTo(HaveOccurred())
			Expect(embDB.Create(&ShipmentCustomer{
				Name:     "Domestic",
				Billing:  PostalBlock{CountryID: &fr.ID},
				Shipping: PostalBlock{CountryID: &fr.ID},
			}).Error).NotTo(HaveOccurred())

			Expect(repo.findAnyByBillingCountryCode("FR")).To(HaveLen(2))
			Expect(repo.findAnyByShippingCountryCode("DE")).To(HaveLen(1))
			Expect(repo.findAnyByBillingCountryCodeAndShippingCountryCode("FR", "DE")).To(HaveLen(1))
			Expect(repo.findAnyByBillingCountryCodeAndShippingCountryCode("FR", "DE")[0].Name).To(Equal("CrossBorder"))
			Expect(repo.findAnyByBillingCountryCodeAndBillingCountryName("FR", "France")).To(HaveLen(2))

			ordered := repo.findAllByNameLikeOrderByBillingCountryCodeAscShippingCountryCodeDesc("%")
			Expect(ordered).To(HaveLen(2))
			Expect(ordered[0].Name).To(Equal("Domestic"))
			Expect(ordered[1].Name).To(Equal("CrossBorder"))
		})

		It("rejects invalid overlapping field and relationship suffixes", func() {
			GetContainer().Reset()

			ovDB := openManagedSQLiteDB(nil)

			repo := &OverlapEntityRepository{}
			nestedRepo := &NestedOverlapNodeRepository{}
			AddBeamFor(ovDB)
			AddBeamFor(repo)
			AddBeamFor(nestedRepo)
			GetContainer().EnableScanning()
			Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

			Expect(repo.findBadByNameOrderByNameAscNameAscNameAscNameAscInvalid).To(BeNil())
			Expect(repo.findBadByNameIsAndNameIsAndInvalid).To(BeNil())
			Expect(nestedRepo.findBadByAAANonExistent).To(BeNil())
			Expect(nestedRepo.findBadByNameOrderByAAAInvalid).To(BeNil())
		})

		It("preserves FROM source table and qualifies QueryFields projections when a later scope aliases FROM", func() {
			GetContainer().Reset()

			qfDB := openManagedSQLiteDB(&gorm.Config{QueryFields: true})
			Expect(qfDB.AutoMigrate(&Country{}, &Company{}, &Customer{}, &PrimaryAddress{}, &Address{}, &Order{}, &OrderItem{}, &Tag{}, &Note{})).NotTo(HaveOccurred())

			repo := &CustomerRepository{}
			AddBeamFor(qfDB)
			AddBeamFor(repo)
			GetContainer().EnableScanning()
			Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

			aliceQF := Customer{
				Name:    "Alice",
				Code:    "A1",
				Address: PrimaryAddress{City: "Paris", ZipCode: "75001", Country: "FR"},
			}
			Expect(qfDB.Create(&aliceQF).Error).NotTo(HaveOccurred())
			Expect(qfDB.Create(&Customer{
				Name:    "Carol",
				Code:    "C1",
				Address: PrimaryAddress{City: "Paris", ZipCode: "75008", Country: "FR"},
			}).Error).NotTo(HaveOccurred())
			deletedCust := Customer{
				Name:    "Deleted",
				Code:    "D1",
				Address: PrimaryAddress{City: "Paris", ZipCode: "99999", Country: "FR"},
			}
			Expect(qfDB.Create(&deletedCust).Error).NotTo(HaveOccurred())
			Expect(qfDB.Delete(&deletedCust).Error).NotTo(HaveOccurred())

			// Later scope (including a nested scope enqueued by another scope!) adds clause.From
			// with Name: clause.CurrentTable and Alias: "u" -> preserves FROM customers u and excludes soft-deleted rows!
			var rowsCurrent []Customer
			Expect(repo.queryAllByNameLikeOrderByAddressZipCodeDesc("%").
				Scopes(func(d *gorm.DB) *gorm.DB {
					return d.Scopes(func(d2 *gorm.DB) *gorm.DB {
						return d2.Clauses(clause.From{Tables: []clause.Table{{Name: clause.CurrentTable, Alias: "u"}}})
					})
				}).
				Find(&rowsCurrent).Error).NotTo(HaveOccurred())
			Expect(rowsCurrent).To(HaveLen(2))
			Expect(rowsCurrent[0].Name).To(Equal("Carol"))

			// Destination struct with a populated primary key under nested aliased FROM must qualify the PK predicate with alias "u"!
			destWithPK := Customer{Model: gorm.Model{ID: aliceQF.ID}}
			Expect(repo.queryAllByNameLikeOrderByAddressZipCodeDesc("%").
				Scopes(func(d *gorm.DB) *gorm.DB {
					return d.Scopes(func(d2 *gorm.DB) *gorm.DB {
						return d2.Clauses(clause.From{Tables: []clause.Table{{Name: clause.CurrentTable, Alias: "u"}}})
					})
				}).
				Take(&destWithPK).Error).NotTo(HaveOccurred())
			Expect(destWithPK.Name).To(Equal("Alice"))

			// Explicitly qualified caller predicate on customers.id must NOT be rewritten to alias "u".
			callerPredDest := Customer{Model: gorm.Model{ID: aliceQF.ID}}
			dryStmt := repo.queryAllByNameLikeOrderByAddressZipCodeDesc("%").
				Session(&gorm.Session{DryRun: true}).
				Where(clause.Eq{Column: clause.Column{Table: "customers", Name: "id"}, Value: aliceQF.ID}).
				Scopes(func(d *gorm.DB) *gorm.DB {
					return d.Clauses(clause.From{Tables: []clause.Table{{Name: clause.CurrentTable, Alias: "u"}}})
				}).
				Take(&callerPredDest).Statement
			Expect(dryStmt.SQL.String()).To(ContainSubstring("`customers`.`id` = ?"))
			Expect(dryStmt.SQL.String()).To(ContainSubstring("`u`.`id` = ?"))

			// Caller-supplied SELECT qualifier (customers.name) must remain unchanged, while GORM Omits projection rewrites to alias "u".
			var callerSelRows []Customer
			callerSelStmt := repo.queryAllByNameLikeOrderByAddressZipCodeDesc("%").
				Session(&gorm.Session{DryRun: true}).
				Clauses(clause.Select{Columns: []clause.Column{{Table: "customers", Name: "name"}}}).
				Scopes(func(d *gorm.DB) *gorm.DB {
					return d.Clauses(clause.From{Tables: []clause.Table{{Name: clause.CurrentTable, Alias: "u"}}})
				}).
				Find(&callerSelRows).Statement
			Expect(callerSelStmt.SQL.String()).To(ContainSubstring("SELECT `customers`.`name`"))

			omitRows := repo.findAllByNameLikeOrderByAddressZipCodeDesc("%",
				WithOmit("nickname"),
				func(d *gorm.DB) *gorm.DB {
					return d.Clauses(clause.From{Tables: []clause.Table{{Name: clause.CurrentTable, Alias: "u"}}})
				},
			)
			Expect(omitRows).To(HaveLen(2))

			// Association Joins("Address") under aliased FROM rewrites parent qualifiers to "u" while preserving Address.* association qualifiers.
			var joinedRows []Customer
			Expect(repo.queryAllByNameLikeOrderByAddressZipCodeDesc("%").
				Joins("Address").
				Scopes(func(d *gorm.DB) *gorm.DB {
					return d.Clauses(clause.From{Tables: []clause.Table{{Name: clause.CurrentTable, Alias: "u"}}})
				}).
				Find(&joinedRows).Error).NotTo(HaveOccurred())
			Expect(joinedRows).To(HaveLen(2))
			Expect(joinedRows[0].Name).To(Equal("Carol"))
			Expect(joinedRows[0].Address.ZipCode).To(Equal("75008"))

			var joinedDryRows []Customer
			joinedDryStmt := repo.queryAllByNameLikeOrderByAddressZipCodeDesc("%").
				Session(&gorm.Session{DryRun: true}).
				Joins("Address").
				Scopes(func(d *gorm.DB) *gorm.DB {
					return d.Clauses(clause.From{Tables: []clause.Table{{Name: clause.CurrentTable, Alias: "u"}}})
				}).
				Find(&joinedDryRows).Statement
			Expect(joinedDryStmt.SQL.String()).To(ContainSubstring("`u`.`name`"))
			Expect(joinedDryStmt.SQL.String()).To(ContainSubstring("`Address`.`zip_code` AS `Address__zip_code`"))

			// Explicit caller SELECT qualifier remains unchanged even when Joins("Address") is present.
			var callerJoinSelRows []Customer
			callerJoinSelStmt := repo.queryAllByNameLikeOrderByAddressZipCodeDesc("%").
				Session(&gorm.Session{DryRun: true}).
				Joins("Address").
				Clauses(clause.Select{Columns: []clause.Column{{Table: "customers", Name: "name"}}}).
				Scopes(func(d *gorm.DB) *gorm.DB {
					return d.Clauses(clause.From{Tables: []clause.Table{{Name: clause.CurrentTable, Alias: "u"}}})
				}).
				Find(&callerJoinSelRows).Statement
			Expect(callerJoinSelStmt.SQL.String()).To(ContainSubstring("SELECT `customers`.`name`"))

			// Smaller DTO struct & slice destinations (with QueryFields=false) rewrite generated parent qualifiers to alias "u".
			type CustomerSummary struct {
				Name string
				ID   uint
			}
			dtoDB := openManagedSQLiteDB(nil)
			Expect(dtoDB.AutoMigrate(&Country{}, &Company{}, &Customer{}, &PrimaryAddress{}, &Address{}, &Order{}, &OrderItem{}, &Tag{}, &Note{})).NotTo(HaveOccurred())
			Expect(dtoDB.Create(&Customer{Name: "Alice", Code: "A1", Address: PrimaryAddress{City: "Paris", ZipCode: "75001"}}).Error).NotTo(HaveOccurred())
			Expect(dtoDB.Create(&Customer{Name: "Carol", Code: "C1", Address: PrimaryAddress{City: "LA", ZipCode: "90001"}}).Error).NotTo(HaveOccurred())

			GetContainer().Reset()
			dtoRepo := &CustomerRepository{}
			AddBeamFor(dtoDB)
			AddBeamFor(dtoRepo)
			GetContainer().EnableScanning()
			Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

			var dtoSlice []CustomerSummary
			Expect(dtoRepo.queryAllByNameLikeOrderByAddressZipCodeDesc("%").
				Scopes(func(d *gorm.DB) *gorm.DB {
					return d.Clauses(clause.From{Tables: []clause.Table{{Name: clause.CurrentTable, Alias: "u"}}})
				}).
				Find(&dtoSlice).Error).NotTo(HaveOccurred())
			Expect(dtoSlice).To(HaveLen(2))
			Expect(dtoSlice[0].Name).To(Equal("Carol"))

			var dtoOne CustomerSummary
			Expect(dtoRepo.queryAllByNameLikeOrderByAddressZipCodeDesc("%").
				Scopes(func(d *gorm.DB) *gorm.DB {
					return d.Clauses(clause.From{Tables: []clause.Table{{Name: clause.CurrentTable, Alias: "u"}}})
				}).
				Take(&dtoOne).Error).NotTo(HaveOccurred())
			Expect(dtoOne.Name).To(Equal("Carol"))

			// Configured ClauseBuilders["SELECT"] on the DB must still be invoked while alias sync updates QueryFields & SoftDelete!
			customSelectInvoked := false
			cbDB := openManagedSQLiteDB(&gorm.Config{
				QueryFields: true,
				ClauseBuilders: map[string]clause.ClauseBuilder{
					"SELECT": func(c clause.Clause, builder clause.Builder) {
						customSelectInvoked = true
						c.Build(builder)
					},
				},
			})
			Expect(cbDB.AutoMigrate(&Country{}, &Company{}, &Customer{}, &PrimaryAddress{}, &Address{}, &Order{}, &OrderItem{}, &Tag{}, &Note{})).NotTo(HaveOccurred())
			Expect(cbDB.Create(&Customer{Name: "Live", Code: "L1", Address: PrimaryAddress{City: "Paris", ZipCode: "75001"}}).Error).NotTo(HaveOccurred())
			cbDel := Customer{Name: "Gone", Code: "G1", Address: PrimaryAddress{City: "Paris", ZipCode: "99999"}}
			Expect(cbDB.Create(&cbDel).Error).NotTo(HaveOccurred())
			Expect(cbDB.Delete(&cbDel).Error).NotTo(HaveOccurred())

			GetContainer().Reset()
			cbRepo := &CustomerRepository{}
			AddBeamFor(cbDB)
			AddBeamFor(cbRepo)
			GetContainer().EnableScanning()
			Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

			var cbRows []Customer
			Expect(cbRepo.queryAllByNameLikeOrderByAddressZipCodeDesc("%").
				Scopes(func(d *gorm.DB) *gorm.DB {
					return d.Scopes(func(d2 *gorm.DB) *gorm.DB {
						return d2.Clauses(clause.From{Tables: []clause.Table{{Name: clause.CurrentTable, Alias: "u"}}})
					})
				}).
				Find(&cbRows).Error).NotTo(HaveOccurred())
			Expect(customSelectInvoked).To(BeTrue())
			Expect(cbRows).To(HaveLen(1))
			Expect(cbRows[0].Name).To(Equal("Live"))

			// TableExpr with bound variables + clause.From{Name: clause.CurrentTable, Alias: "u"} must preserve TableExpr and vars!
			var rowsSubquery []Customer
			Expect(repo.queryAllByNameLikeOrderByAddressZipCodeDesc("%").
				Table("(SELECT * FROM customers WHERE custom_code = ?)", "A1").
				Clauses(clause.From{Tables: []clause.Table{{Name: clause.CurrentTable, Alias: "u"}}}).
				Find(&rowsSubquery).Error).NotTo(HaveOccurred())
			Expect(rowsSubquery).To(HaveLen(1))
			Expect(rowsSubquery[0].Name).To(Equal("Alice"))

			// Qualified TableExpr (main.customers) + clause.From{Name: clause.CurrentTable, Alias: "u"} preserves qualified source!
			var rowsQualified []Customer
			Expect(repo.queryAllByNameLikeOrderByAddressZipCodeDesc("%").
				Table("main.customers").
				Clauses(clause.From{Tables: []clause.Table{{Name: clause.CurrentTable, Alias: "u"}}}).
				Find(&rowsQualified).Error).NotTo(HaveOccurred())
			Expect(rowsQualified).To(HaveLen(2))
			Expect(rowsQualified[0].Name).To(Equal("Carol"))

			// Variadic clause.From with Name: clause.CurrentTable and Alias: "u" on non-order query too
			varRes := repo.findAnyByAddressZipCode("75001", func(d *gorm.DB) *gorm.DB {
				return d.Clauses(clause.From{Tables: []clause.Table{{Name: clause.CurrentTable, Alias: "u"}}})
			})
			Expect(varRes).To(HaveLen(1))
			Expect(varRes[0].Name).To(Equal("Alice"))

			// Later scope with explicit table name + alias
			var rowsExplicit []Customer
			Expect(repo.queryAllByNameLikeOrderByAddressZipCodeDesc("%").
				Scopes(func(d *gorm.DB) *gorm.DB {
					return d.Clauses(clause.From{Tables: []clause.Table{{Name: "customers", Alias: "u"}}})
				}).
				Find(&rowsExplicit).Error).NotTo(HaveOccurred())
			Expect(rowsExplicit).To(HaveLen(2))
			Expect(rowsExplicit[0].Name).To(Equal("Carol"))
		})

		It("parenthesizes model QueryClauses with OR, rewrites AddVar CurrentTable columns, and propagates Context", func() {
			GetContainer().Reset()

			ctxDB := openManagedSQLiteDB(nil)
			Expect(ctxDB.AutoMigrate(&CtxParent{}, &CtxChild{})).NotTo(HaveOccurred())

			repo := &CtxParentRepository{}
			AddBeamFor(ctxDB)
			AddBeamFor(repo)
			GetContainer().EnableScanning()
			Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

			delOne := OrAndCtxSoftDelete(1)
			delZero := OrAndCtxSoftDelete(0)

			// Parent 1: has a matching child with IsDel == nil (OR branch) for tenant "t1", and VerA == VerB.
			Expect(ctxDB.Create(&CtxParent{
				Name: "P1",
				Children: []CtxChild{
					{Label: "L1", Tenant: "t1", VerA: 5, VerB: 5, IsDel: nil},
				},
			}).Error).NotTo(HaveOccurred())

			// Parent 2: has ONLY deleted (IsDel == 1) or mismatched VerA != VerB children -> must NOT match P1's OR branch!
			Expect(ctxDB.Create(&CtxParent{
				Name: "P2",
				Children: []CtxChild{
					{Label: "L2", Tenant: "t1", VerA: 5, VerB: 5, IsDel: &delOne},
					{Label: "L3", Tenant: "t1", VerA: 1, VerB: 2, IsDel: &delZero},
				},
			}).Error).NotTo(HaveOccurred())

			// Parent 3: active child for tenant "t2".
			Expect(ctxDB.Create(&CtxParent{
				Name: "P3",
				Children: []CtxChild{
					{Label: "A0", Tenant: "t2", VerA: 3, VerB: 3, IsDel: &delZero},
				},
			}).Error).NotTo(HaveOccurred())

			// Without tenant context: P1 and P3 match (P2 does NOT leak via unparenthesized OR!).
			allMatched := repo.findAnyByChildrenIsNotNull()
			Expect(allMatched).To(HaveLen(2))
			Expect([]string{allMatched[0].Name, allMatched[1].Name}).To(ConsistOf("P1", "P3"))

			// With tenant context "t1": only P1 matches.
			t1Only := repo.findAnyByChildrenIsNotNull(func(d *gorm.DB) *gorm.DB {
				return d.WithContext(context.WithValue(context.Background(), scopeTenantCtxKey, "t1"))
			})
			Expect(t1Only).To(HaveLen(1))
			Expect(t1Only[0].Name).To(Equal("P1"))

			// Context also propagates into 1-to-1 OrderBy subquery QueryClauses.
			// Under tenant "t2", only P3 has a non-NULL label ("A0"); NULLs sort first in SQLite ASC, so P3 must be last.
			var orderedT2 []CtxParent
			Expect(repo.queryAllByNameLikeOrderByChildLabelAsc("%").
				WithContext(context.WithValue(context.Background(), scopeTenantCtxKey, "t2")).
				Find(&orderedT2).Error).NotTo(HaveOccurred())
			Expect(orderedT2).To(HaveLen(3))
			Expect(orderedT2[2].Name).To(Equal("P3"))
		})

		It("discovers flat and relationship methods when default-namer schema.Parse reports a custom-namer FK error", func() {
			GetContainer().Reset()

			partDB := openManagedSQLiteDB(&gorm.Config{
				NamingStrategy: customFKNamer{},
			})
			Expect(partDB.AutoMigrate(&PartialSchemaEntity{}, &PartialFKChild{}, &Tag{})).NotTo(HaveOccurred())
			lbl := Tag{Name: "lbl1"}
			Expect(partDB.Create(&lbl).Error).NotTo(HaveOccurred())
			Expect(partDB.Create(&PartialSchemaEntity{
				Name:   "Works",
				Child:  PartialFKChild{Name: "Kid"},
				Labels: []Tag{lbl},
			}).Error).NotTo(HaveOccurred())

			repo := &PartialSchemaEntityRepository{}
			AddBeamFor(partDB)
			AddBeamFor(repo)
			GetContainer().EnableScanning()
			Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

			Expect(repo.findByName).NotTo(BeNil())
			found := repo.findByName("Works")
			Expect(found).NotTo(BeNil())
			Expect(found.Name).To(Equal("Works"))

			Expect(repo.findByChildName).NotTo(BeNil())
			byChild := repo.findByChildName("Kid")
			Expect(byChild).NotTo(BeNil())
			Expect(byChild.Name).To(Equal("Works"))

			Expect(repo.findAnyByChildrenName("Kid")).To(HaveLen(1))
			Expect(repo.findAnyByLabelsName("lbl1")).To(HaveLen(1))
			Expect(repo.findBadByNameOrderByChildrenName).To(BeNil())

			// Executing unresolved fallback relation against a default-namer DB must return a build error, not invalid SQL.
			GetContainer().Reset()
			defaultNamerDB := openManagedSQLiteDB(nil)
			unresolvedRepo := &PartialSchemaEntityRepository{}
			AddBeamFor(defaultNamerDB)
			AddBeamFor(unresolvedRepo)
			GetContainer().EnableScanning()
			Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

			_, relErr := unresolvedRepo.findWithErrorByChildName("Kid")
			Expect(relErr).To(HaveOccurred())
			_, ordErr := unresolvedRepo.findAllByNameLikeOrderByChildNameAsc("%")
			Expect(ordErr).To(HaveOccurred())
		})

		It("preserves clause.From JOINs and resolves child clause.PrimaryColumn in relationship QueryClauses", func() {
			GetContainer().Reset()

			joinDB := openManagedSQLiteDB(nil)
			Expect(joinDB.SetupJoinTable(&CustomPKParent{}, "Tags", &CustomPKParentTag{})).NotTo(HaveOccurred())
			Expect(joinDB.AutoMigrate(&ChildStatus{}, &CustomPKTag{}, &CustomPKParent{}, &CustomPKChild{}, &CustomPKLeaf{}, &CustomPKParentTag{})).NotTo(HaveOccurred())

			repo := &CustomPKParentRepository{}
			AddBeamFor(joinDB)
			AddBeamFor(repo)
			GetContainer().EnableScanning()
			Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

			Expect(joinDB.Create(&ChildStatus{ChildCode: "C-OK", Active: true}).Error).NotTo(HaveOccurred())
			Expect(joinDB.Create(&ChildStatus{ChildCode: "C-OK-2", Active: true}).Error).NotTo(HaveOccurred())
			Expect(joinDB.Create(&ChildStatus{ChildCode: "C-INACTIVE", Active: false}).Error).NotTo(HaveOccurred())
			Expect(joinDB.Create(&ChildStatus{ChildCode: "EXCLUDED", Active: true}).Error).NotTo(HaveOccurred())
			Expect(joinDB.Create(&ChildStatus{ChildCode: "L-OK-1", Active: true}).Error).NotTo(HaveOccurred())
			Expect(joinDB.Create(&ChildStatus{ChildCode: "L-OK-2", Active: true}).Error).NotTo(HaveOccurred())
			Expect(joinDB.Create(&ChildStatus{ChildCode: "L-INACTIVE-1", Active: false}).Error).NotTo(HaveOccurred())
			Expect(joinDB.Create(&ChildStatus{ChildCode: "L-INACTIVE-2", Active: false}).Error).NotTo(HaveOccurred())
			Expect(joinDB.Create(&ChildStatus{ChildCode: "TAG-OK", Active: true}).Error).NotTo(HaveOccurred())
			Expect(joinDB.Create(&ChildStatus{ChildCode: "TAG-INACTIVE", Active: false}).Error).NotTo(HaveOccurred())
			Expect(joinDB.Create(&ChildStatus{ChildCode: "JT-OK", Active: true}).Error).NotTo(HaveOccurred())
			Expect(joinDB.Create(&ChildStatus{ChildCode: "JT-OK-2", Active: true}).Error).NotTo(HaveOccurred())
			Expect(joinDB.Create(&ChildStatus{ChildCode: "JT-INACTIVE", Active: false}).Error).NotTo(HaveOccurred())

			activeTag := CustomPKTag{Code: "TAG-OK", Name: "VIP"}
			inactiveTag := CustomPKTag{Code: "TAG-INACTIVE", Name: "VIP"}
			Expect(joinDB.Create(&activeTag).Error).NotTo(HaveOccurred())
			Expect(joinDB.Create(&inactiveTag).Error).NotTo(HaveOccurred())

			matchedParent := CustomPKParent{
				Name: "Matched",
				Children: []CustomPKChild{{
					Code:  "C-OK",
					Label: "B",
					Leaf:  CustomPKLeaf{Code: "L-OK-1", Label: "Z-LEAF"},
				}},
			}
			Expect(joinDB.Create(&matchedParent).Error).NotTo(HaveOccurred())
			inactiveLeafParent := CustomPKParent{
				Name: "InactiveLeaf",
				Children: []CustomPKChild{{
					Code:  "C-OK-2",
					Label: "A",
					Leaf:  CustomPKLeaf{Code: "L-INACTIVE-2", Label: "A-LEAF"},
				}},
			}
			Expect(joinDB.Create(&inactiveLeafParent).Error).NotTo(HaveOccurred())
			inactiveChildParent := CustomPKParent{
				Name: "InactiveChild",
				Children: []CustomPKChild{{
					Code:  "C-INACTIVE",
					Label: "A",
					Leaf:  CustomPKLeaf{Code: "L-OK-2", Label: "A-LEAF"},
				}},
			}
			Expect(joinDB.Create(&inactiveChildParent).Error).NotTo(HaveOccurred())
			Expect(joinDB.Create(&CustomPKParent{
				Name: "ExcludedByPK",
				Children: []CustomPKChild{{
					Code:  "EXCLUDED",
					Label: "A",
					Leaf:  CustomPKLeaf{Code: "L-INACTIVE-1", Label: "B-LEAF"},
				}},
			}).Error).NotTo(HaveOccurred())

			// Matched: active join link + active tag -> matches.
			// InactiveLeaf: inactive join link + active tag -> excluded by join-model lookup JOIN.
			// InactiveChild: active join link + inactive tag -> excluded by child-model lookup JOIN.
			Expect(joinDB.Create(&CustomPKParentTag{Code: "JT-OK", CustomPKParentID: matchedParent.ID, CustomPKTagCode: activeTag.Code}).Error).NotTo(HaveOccurred())
			Expect(joinDB.Create(&CustomPKParentTag{Code: "JT-INACTIVE", CustomPKParentID: inactiveLeafParent.ID, CustomPKTagCode: activeTag.Code}).Error).NotTo(HaveOccurred())
			Expect(joinDB.Create(&CustomPKParentTag{Code: "JT-OK-2", CustomPKParentID: inactiveChildParent.ID, CustomPKTagCode: inactiveTag.Code}).Error).NotTo(HaveOccurred())

			// Only "Matched" and "InactiveLeaf" pass BOTH the child_statuses JOIN (active=true) AND child PrimaryColumn <> "EXCLUDED".
			res := repo.findAnyByChildrenIsNotNull()
			Expect(res).To(HaveLen(2))
			Expect([]string{res[0].Name, res[1].Name}).To(ConsistOf("Matched", "InactiveLeaf"))

			// Unscoped includes all 4 parents.
			Expect(repo.findAnyByChildrenIsNotNull(WithUnscoped())).To(HaveLen(4))

			// Many2Many with colliding child-model and join-model lookup JOIN aliases ("cs") isolates both namespaces and enforces both models' predicates.
			taggedScoped := repo.findAnyByTagsName("VIP")
			Expect(taggedScoped).To(HaveLen(1))
			Expect(taggedScoped[0].Name).To(Equal("Matched"))
			Expect(repo.findAnyByTagsName("VIP", WithUnscoped())).To(HaveLen(3))

			// 1-to-1 OrderBy subquery also preserves the child_statuses JOIN and resolves child PrimaryColumn.
			ordered := repo.findAllByNameLikeOrderByChildLabelAsc("%")
			Expect(ordered).To(HaveLen(4))
			Expect(ordered[2].Name).To(Equal("InactiveLeaf"))
			Expect(ordered[3].Name).To(Equal("Matched"))

			// Multi-hop 1-to-1 OrderBy isolates hop JOIN namespaces when BOTH hops join child_statuses AS cs:
			// InactiveChild fails hop 0 cs.active, ExcludedByPK fails hop 0 PK, InactiveLeaf passes hop 0 but fails hop 1 cs.active.
			multiOrdered := repo.findAllByNameLikeOrderByChildLeafLabelAsc("%")
			Expect(multiOrdered).To(HaveLen(4))
			Expect(multiOrdered[3].Name).To(Equal("Matched"))

			// Derived-table projection explicitly selects implicit SQLite rowid when ordered by Child.Leaf.RowID.
			multiRowID := repo.findAllByNameLikeOrderByChildLeafRowIDAsc("%")
			Expect(multiRowID).To(HaveLen(4))
			Expect(multiRowID[3].Name).To(Equal("Matched"))
		})

		It("emits all composite primary-key columns in schema order as single-row tie-breakers", func() {
			GetContainer().Reset()

			compDB := openManagedSQLiteDB(nil)
			Expect(compDB.AutoMigrate(&CompositePKItem{})).NotTo(HaveOccurred())

			repo := &CompositePKItemRepository{}
			AddBeamFor(compDB)
			AddBeamFor(repo)
			GetContainer().EnableScanning()
			Expect(GetContainer().Initialize()).NotTo(HaveOccurred())

			// Same Name, same TenantID, different Code -> composite PK (Code, TenantID) order deterministically picks "A".
			Expect(compDB.Create(&CompositePKItem{TenantID: 1, Code: "B", Name: "dup"}).Error).NotTo(HaveOccurred())
			Expect(compDB.Create(&CompositePKItem{TenantID: 1, Code: "A", Name: "dup"}).Error).NotTo(HaveOccurred())
			Expect(compDB.Create(&CompositePKItem{TenantID: 2, Code: "A", Name: "dup"}).Error).NotTo(HaveOccurred())

			found := repo.findByName("dup")
			Expect(found).NotTo(BeNil())
			Expect(found.Code).To(Equal("A"))
			Expect(found.TenantID).To(Equal(uint(1)))
		})
	})
})
