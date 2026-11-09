// Package mongostore provides a interlocutor.Store backed by a MongoDB collection,
// using the official driver (go.mongodb.org/mongo-driver/v2).
//
// JSON field names are translated to BSON names using each field's `bson` tag
// (falling back to the lower-cased Go field name, as the driver does). The ID
// field should be tagged `bson:"_id"`.
//
// Filters may use dotted paths into nested structs and maps. The
// case-insensitive flag applies a collation (locale "en", strength 2) to the
// whole query, so both comparisons and sorting ignore case.
package mongostore

import (
	"context"
	"errors"
	"reflect"
	"strings"

	"github.com/aifimmunology/go-interlocutor"
	"github.com/aifimmunology/go-interlocutor/internal/model"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Store is a MongoDB-backed Store[T].
type Store[T any] struct {
	coll *mongo.Collection
	info *model.Info
}

// New creates a Store over coll.
func New[T any](coll *mongo.Collection) *Store[T] {
	return &Store[T]{coll: coll, info: model.Of[T]()}
}

// Collection exposes the underlying collection, e.g. for aggregations or
// index creation that interlocutor does not abstract.
func (s *Store[T]) Collection() *mongo.Collection { return s.coll }

// bsonPath converts a JSON path ("address.city") to its BSON path.
func (s *Store[T]) bsonPath(path string) (string, error) {
	segs := strings.Split(path, ".")
	f, ok := s.info.Field(segs[0])
	if !ok {
		return "", interlocutor.BadRequest("unknown field %q", segs[0])
	}
	out := []string{f.Bson}
	t := f.Type
	for _, seg := range segs[1:] {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		switch t.Kind() {
		case reflect.Map:
			out = append(out, seg)
			t = t.Elem()
		case reflect.Struct:
			sf, ok := model.OfTypeNoID(t).Field(seg)
			if !ok {
				return "", interlocutor.BadRequest("unknown field %q", path)
			}
			out = append(out, sf.Bson)
			t = sf.Type
		default:
			return "", interlocutor.BadRequest("unknown field %q", path)
		}
	}
	return strings.Join(out, "."), nil
}

func (s *Store[T]) filter(f interlocutor.Filter, extra ...bson.E) (bson.D, error) {
	d := bson.D{}
	d = append(d, extra...)
	for name, cond := range f {
		p, err := s.bsonPath(name)
		if err != nil {
			return nil, err
		}
		if ops, ok := interlocutor.IsOperatorMap(cond); ok {
			m := bson.D{}
			for op, v := range ops {
				if !interlocutor.Operators[op] {
					return nil, interlocutor.BadRequest("unsupported operator %q", op)
				}
				m = append(m, bson.E{Key: op, Value: v})
			}
			d = append(d, bson.E{Key: p, Value: m})
		} else {
			d = append(d, bson.E{Key: p, Value: cond})
		}
	}
	return d, nil
}

func (s *Store[T]) idKey() string { return s.info.ID.Bson }

func translate(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, mongo.ErrNoDocuments):
		return interlocutor.NotFound("record not found")
	case mongo.IsDuplicateKeyError(err):
		return interlocutor.Wrap(err, interlocutor.KindConflict, "a record with that key already exists")
	}
	return err
}

var ci = &options.Collation{Locale: "en", Strength: 2}

func (s *Store[T]) Create(ctx context.Context, v *T) (*T, error) {
	cp := *v
	if _, err := s.coll.InsertOne(ctx, &cp); err != nil {
		return nil, translate(err)
	}
	return &cp, nil
}

func (s *Store[T]) Get(ctx context.Context, id any) (*T, error) {
	out := new(T)
	if err := s.coll.FindOne(ctx, bson.D{{Key: s.idKey(), Value: id}}).Decode(out); err != nil {
		return nil, translate(err)
	}
	return out, nil
}

// Delete uses FindOneAndDelete, so the returned record is exactly the one
// removed.
func (s *Store[T]) Delete(ctx context.Context, id any) (*T, error) {
	out := new(T)
	err := s.coll.FindOneAndDelete(ctx, bson.D{{Key: s.idKey(), Value: id}}).Decode(out)
	if err != nil {
		return nil, translate(err)
	}
	return out, nil
}

func (s *Store[T]) Update(ctx context.Context, id any, patch interlocutor.Patch, cond interlocutor.Filter) (*T, error) {
	set := bson.D{}
	for name, val := range patch {
		p, err := s.bsonPath(name)
		if err != nil {
			return nil, err
		}
		set = append(set, bson.E{Key: p, Value: val})
	}
	filter, err := s.filter(cond, bson.E{Key: s.idKey(), Value: id})
	if err != nil {
		return nil, err
	}
	out := new(T)
	err = s.coll.FindOneAndUpdate(ctx, filter, bson.D{{Key: "$set", Value: set}},
		options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(out)
	if errors.Is(err, mongo.ErrNoDocuments) && cond != nil {
		// Either the record is missing or the condition failed.
		n, cerr := s.coll.CountDocuments(ctx, bson.D{{Key: s.idKey(), Value: id}})
		if cerr != nil {
			return nil, cerr
		}
		if n > 0 {
			return nil, interlocutor.PreconditionFailed("update precondition failed")
		}
	}
	if err != nil {
		return nil, translate(err)
	}
	return out, nil
}

func (s *Store[T]) Find(ctx context.Context, f interlocutor.Filter, p interlocutor.Page) ([]T, error) {
	filter, err := s.filter(f)
	if err != nil {
		return nil, err
	}
	opts := options.Find()
	if p.CaseInsensitive {
		opts.SetCollation(ci)
	}
	if len(p.Sort) > 0 {
		sort := bson.D{}
		for _, name := range p.Sort {
			dir := 1
			if strings.HasPrefix(name, "-") {
				dir, name = -1, name[1:]
			}
			bp, err := s.bsonPath(name)
			if err != nil {
				return nil, err
			}
			sort = append(sort, bson.E{Key: bp, Value: dir})
		}
		opts.SetSort(sort)
	}
	if len(p.Select) > 0 {
		proj := bson.D{}
		for _, name := range p.Select {
			bp, err := s.bsonPath(name)
			if err != nil {
				return nil, err
			}
			proj = append(proj, bson.E{Key: bp, Value: 1})
		}
		opts.SetProjection(proj)
	}
	if o := p.Offset(); o > 0 {
		opts.SetSkip(int64(o))
	}
	if l := p.Limit(); l > 0 {
		opts.SetLimit(int64(l))
	}
	cur, err := s.coll.Find(ctx, filter, opts)
	if err != nil {
		return nil, translate(err)
	}
	out := []T{}
	if err := cur.All(ctx, &out); err != nil {
		return nil, translate(err)
	}
	return out, nil
}

func (s *Store[T]) Count(ctx context.Context, f interlocutor.Filter) (int64, error) {
	filter, err := s.filter(f)
	if err != nil {
		return 0, err
	}
	n, err := s.coll.CountDocuments(ctx, filter)
	return n, translate(err)
}

func (s *Store[T]) Distinct(ctx context.Context, field string, f interlocutor.Filter) ([]any, error) {
	bp, err := s.bsonPath(field)
	if err != nil {
		return nil, err
	}
	filter, err := s.filter(f)
	if err != nil {
		return nil, err
	}
	var out []any
	if err := s.coll.Distinct(ctx, bp, filter).Decode(&out); err != nil {
		return nil, translate(err)
	}
	if out == nil {
		out = []any{}
	}
	return out, nil
}
