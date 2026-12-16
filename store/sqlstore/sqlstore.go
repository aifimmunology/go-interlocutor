// Package sqlstore provides a interlocutor.Store backed by any database GORM
// supports (MySQL, Postgres, SQLite, ...).
//
// Records are ordinary GORM models: mark the primary key with
// `gorm:"primaryKey"` (or name it ID). Column names come from GORM's naming
// strategy; interlocutor maps JSON field names to columns through GORM's schema, so
// only real columns can ever reach a query.
//
// MySQL note: in strict mode MySQL rejects the zero time.Time (it is sent as
// '0000-00-00'). Use *time.Time for optional timestamps, or a NULL-able
// column, as with any GORM model.
//
// SQLite note: Delete and Update are read-then-write transactions that SQLite
// cannot run concurrently on separate connections, so the store serializes
// them. For file databases also set a busy timeout and WAL in the DSN, e.g.
// "file:app.db?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)".
//
// Dotted filter paths (into nested structs or maps) are not supported and are
// rejected with a 400. The case-insensitive flag affects sorting of string
// columns; filter comparisons follow the database's collation.
package sqlstore

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/aifimmunology/go-interlocutor"
	"github.com/aifimmunology/go-interlocutor/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

// Store is a GORM-backed Store[T].
type Store[T any] struct {
	db   *gorm.DB
	info *model.Info
	sch  *schema.Schema
	cols map[string]*schema.Field // JSON name -> GORM field

	// wmu serializes read-then-write transactions (Delete, Update) on SQLite.
	// SQLite's deferred BEGIN takes a read lock and then upgrades it on the
	// first write; two such transactions upgrading at once deadlock and one
	// fails immediately with "database is locked", which busy_timeout cannot
	// fix. Other dialects lock rows properly and skip this.
	wmu    sync.Mutex
	sqlite bool
}

// lockWrites serializes a read-then-write transaction on SQLite; it is a
// no-op elsewhere. Call the returned func to release.
func (s *Store[T]) lockWrites() func() {
	if !s.sqlite {
		return func() {}
	}
	s.wmu.Lock()
	return s.wmu.Unlock
}

// New creates a Store. It panics if T cannot be parsed as a GORM model.
func New[T any](db *gorm.DB) *Store[T] {
	info := model.Of[T]()
	sch, err := schema.Parse(new(T), &sync.Map{}, db.NamingStrategy)
	if err != nil {
		panic("interlocutor/sqlstore: " + err.Error())
	}
	cols := map[string]*schema.Field{}
	for _, f := range info.Fields {
		if gf, ok := sch.FieldsByName[f.GoName]; ok && gf.DBName != "" {
			cols[f.JSON] = gf
		}
	}
	return &Store[T]{db: db, info: info, sch: sch, cols: cols, sqlite: db.Name() == "sqlite"}
}

// Migrate creates or updates the table for T (a convenience over AutoMigrate).
func (s *Store[T]) Migrate() error { return s.db.AutoMigrate(new(T)) }

func (s *Store[T]) col(jsonName string) (*schema.Field, error) {
	f, ok := s.cols[jsonName]
	if !ok {
		if strings.Contains(jsonName, ".") {
			return nil, interlocutor.BadRequest("sql store does not support nested field paths (%q)", jsonName)
		}
		return nil, interlocutor.BadRequest("unknown field %q", jsonName)
	}
	return f, nil
}

func (s *Store[T]) idCond(id any) clause.Expression {
	return clause.Eq{Column: clause.Column{Table: clause.CurrentTable, Name: s.cols[s.info.ID.JSON].DBName}, Value: id}
}

func translate(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, gorm.ErrRecordNotFound):
		return interlocutor.NotFound("record not found")
	case errors.Is(err, gorm.ErrDuplicatedKey):
		return interlocutor.Conflict("a record with that key already exists")
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "unique constraint") || strings.Contains(msg, "duplicate entry") ||
		strings.Contains(msg, "duplicate key") {
		return interlocutor.Wrap(err, interlocutor.KindConflict, "a record with that key already exists")
	}
	return err
}

func (s *Store[T]) Create(ctx context.Context, v *T) (*T, error) {
	cp := *v
	if err := s.db.WithContext(ctx).Create(&cp).Error; err != nil {
		return nil, translate(err)
	}
	return &cp, nil
}

func (s *Store[T]) Get(ctx context.Context, id any) (*T, error) {
	out := new(T)
	err := s.db.WithContext(ctx).Clauses(s.idCond(id)).Take(out).Error
	if err != nil {
		return nil, translate(err)
	}
	return out, nil
}

// Delete reads the row under a write lock (SELECT ... FOR UPDATE where the
// dialect supports it) and deletes it in the same transaction, so the
// returned record is exactly the one removed. MySQL has no DELETE ... RETURNING,
// so this one portable path is used for every dialect; SQLite serializes
// writers itself.
func (s *Store[T]) Delete(ctx context.Context, id any) (*T, error) {
	out := new(T)
	defer s.lockWrites()()
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}, s.idCond(id)).Take(out).Error; err != nil {
			return translate(err)
		}
		res := tx.Clauses(s.idCond(id)).Delete(new(T))
		if res.Error != nil {
			return translate(res.Error)
		}
		if res.RowsAffected == 0 {
			return interlocutor.NotFound("record not found")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store[T]) Update(ctx context.Context, id any, patch interlocutor.Patch, cond interlocutor.Filter) (*T, error) {
	var out *T
	defer s.lockWrites()()
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		cur := new(T)
		if err := tx.Clauses(s.idCond(id)).Take(cur).Error; err != nil {
			return translate(err)
		}
		// Merge the patch through JSON so struct/slice/map columns with
		// GORM serializers behave exactly as they do on Create.
		curJSON, _ := json.Marshal(cur)
		merged := map[string]json.RawMessage{}
		_ = json.Unmarshal(curJSON, &merged)
		var sel []string
		for name, val := range patch {
			f, err := s.col(name)
			if err != nil {
				return err
			}
			b, err := json.Marshal(val)
			if err != nil {
				return interlocutor.BadRequest("invalid value for %q: %v", name, err)
			}
			merged[name] = b
			sel = append(sel, f.Name)
		}
		mb, _ := json.Marshal(merged)
		next := new(T)
		if err := json.Unmarshal(mb, next); err != nil {
			return interlocutor.BadRequest("update produced an invalid record: %v", err)
		}
		q := tx.Model(next).Select(sel).Clauses(s.idCond(id))
		if cond != nil {
			exprs, err := s.where(cond)
			if err != nil {
				return err
			}
			q = q.Clauses(clause.Where{Exprs: exprs})
		}
		res := q.Updates(next)
		if res.Error != nil {
			return translate(res.Error)
		}
		if cond != nil && res.RowsAffected == 0 {
			// The row existed a moment ago, so the condition didn't hold
			// (or nothing changed, which a changing ETag rules out).
			return interlocutor.PreconditionFailed("update precondition failed")
		}
		out = new(T)
		return translate(tx.Clauses(s.idCond(id)).Take(out).Error)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store[T]) where(f interlocutor.Filter) ([]clause.Expression, error) {
	var exprs []clause.Expression
	for name, cond := range f {
		gf, err := s.col(name)
		if err != nil {
			return nil, err
		}
		c := clause.Column{Table: clause.CurrentTable, Name: gf.DBName}
		ops, isOps := interlocutor.IsOperatorMap(cond)
		if !isOps {
			ops = map[string]any{interlocutor.OpEq: cond}
		}
		for op, v := range ops {
			if err := scalarOrList(op, v, name); err != nil {
				return nil, err
			}
			switch op {
			case interlocutor.OpEq:
				exprs = append(exprs, clause.Eq{Column: c, Value: v})
			case interlocutor.OpNe:
				exprs = append(exprs, clause.Neq{Column: c, Value: v})
			case interlocutor.OpGt:
				exprs = append(exprs, clause.Gt{Column: c, Value: v})
			case interlocutor.OpGte:
				exprs = append(exprs, clause.Gte{Column: c, Value: v})
			case interlocutor.OpLt:
				exprs = append(exprs, clause.Lt{Column: c, Value: v})
			case interlocutor.OpLte:
				exprs = append(exprs, clause.Lte{Column: c, Value: v})
			case interlocutor.OpIn, interlocutor.OpNin:
				list, ok := v.([]any)
				if !ok {
					return nil, interlocutor.BadRequest("%s needs a list", op)
				}
				if len(list) == 0 { // IN () is invalid SQL
					if op == interlocutor.OpIn {
						exprs = append(exprs, clause.Expr{SQL: "1 = 0"})
					}
					continue
				}
				in := clause.IN{Column: c, Values: list}
				if op == interlocutor.OpIn {
					exprs = append(exprs, in)
				} else {
					exprs = append(exprs, clause.Not(in))
				}
			default:
				return nil, interlocutor.BadRequest("unsupported operator %q", op)
			}
		}
	}
	return exprs, nil
}

// scalarOrList rejects values a SQL driver cannot bind (maps, structs,
// nested arrays), so they become a 400 instead of a driver error.
func scalarOrList(op string, v any, field string) error {
	if op == interlocutor.OpIn || op == interlocutor.OpNin {
		list, ok := v.([]any)
		if !ok {
			return interlocutor.BadRequest("%s needs a list", op)
		}
		for _, e := range list {
			if !isScalar(e) {
				return interlocutor.BadRequest("sql store cannot filter field %q by a composite value", field)
			}
		}
		return nil
	}
	if !isScalar(v) {
		return interlocutor.BadRequest("sql store cannot filter field %q by a composite value", field)
	}
	return nil
}

func isScalar(v any) bool {
	switch v.(type) {
	case nil, time.Time, []byte, driver.Valuer:
		return true
	}
	switch reflect.ValueOf(v).Kind() {
	case reflect.Bool, reflect.String,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	}
	return false
}

func (s *Store[T]) base(ctx context.Context, f interlocutor.Filter) (*gorm.DB, error) {
	q := s.db.WithContext(ctx).Model(new(T))
	exprs, err := s.where(f)
	if err != nil {
		return nil, err
	}
	if len(exprs) > 0 {
		q = q.Clauses(clause.Where{Exprs: exprs})
	}
	return q, nil
}

func (s *Store[T]) Find(ctx context.Context, f interlocutor.Filter, p interlocutor.Page) ([]T, error) {
	q, err := s.base(ctx, f)
	if err != nil {
		return nil, err
	}
	if len(p.Select) > 0 {
		var sel []string
		for _, name := range p.Select {
			gf, err := s.col(name)
			if err != nil {
				return nil, err
			}
			sel = append(sel, gf.DBName)
		}
		q = q.Select(sel)
	}
	for _, name := range p.Sort {
		desc := strings.HasPrefix(name, "-")
		gf, err := s.col(strings.TrimPrefix(name, "-"))
		if err != nil {
			return nil, err
		}
		col := clause.Column{Table: clause.CurrentTable, Name: gf.DBName}
		if p.CaseInsensitive && gf.FieldType.Kind() == reflect.String {
			q = q.Order(clause.OrderBy{Expression: clause.Expr{SQL: "LOWER(?)" + dir(desc), Vars: []any{col}}})
		} else {
			q = q.Order(clause.OrderByColumn{Column: col, Desc: desc})
		}
	}
	if len(p.Sort) == 0 && (p.Limit() > 0 || p.Offset() > 0) {
		// Stable paging needs a total order.
		q = q.Order(clause.OrderByColumn{Column: clause.Column{Table: clause.CurrentTable, Name: s.cols[s.info.ID.JSON].DBName}})
	}
	if l := p.Limit(); l > 0 {
		q = q.Limit(l)
	}
	if o := p.Offset(); o > 0 {
		if p.Limit() == 0 {
			q = q.Limit(1<<31 - 1) // MySQL/SQLite require LIMIT with OFFSET
		}
		q = q.Offset(o)
	}
	out := []T{}
	if err := q.Find(&out).Error; err != nil {
		return nil, translate(err)
	}
	return out, nil
}

func dir(desc bool) string {
	if desc {
		return " DESC"
	}
	return ""
}

func (s *Store[T]) Count(ctx context.Context, f interlocutor.Filter) (int64, error) {
	q, err := s.base(ctx, f)
	if err != nil {
		return 0, err
	}
	var n int64
	return n, translate(q.Count(&n).Error)
}

func (s *Store[T]) Distinct(ctx context.Context, field string, f interlocutor.Filter) ([]any, error) {
	gf, err := s.col(field)
	if err != nil {
		return nil, err
	}
	q, err := s.base(ctx, f)
	if err != nil {
		return nil, err
	}
	rv := reflect.New(reflect.SliceOf(gf.FieldType))
	if err := q.Distinct(gf.DBName).Pluck(gf.DBName, rv.Interface()).Error; err != nil {
		return nil, translate(err)
	}
	out := make([]any, rv.Elem().Len())
	for i := range out {
		out[i] = rv.Elem().Index(i).Interface()
	}
	return out, nil
}
