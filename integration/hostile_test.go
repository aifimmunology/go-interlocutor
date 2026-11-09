package integration_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/aifimmunology/go-interlocutor"
	"github.com/aifimmunology/go-interlocutor/store/memory"
	"github.com/aifimmunology/go-interlocutor/store/mongostore"
	"github.com/aifimmunology/go-interlocutor/store/sqlstore"
	"github.com/glebarez/sqlite"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type Doc struct {
	ID   string         `json:"id" bson:"_id" gorm:"primaryKey"`
	Name string         `json:"name" bson:"name"`
	Meta map[string]any `json:"meta" bson:"meta" gorm:"serializer:json"`
	Data any            `json:"data" bson:"data" gorm:"serializer:json"`
}

// Hostile or odd filters must produce 2xx/4xx on every real store, never a
// 500 from a driver error, and must never match more than they should.
func TestHostileFiltersOnEveryStore(t *testing.T) {
	stores := map[string]func(t *testing.T) interlocutor.Store[Doc]{
		"memory": func(t *testing.T) interlocutor.Store[Doc] { return memory.New[Doc]() },
		"sql": func(t *testing.T) interlocutor.Store[Doc] {
			db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:h%d?mode=memory&cache=shared", time.Now().UnixNano())),
				&gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			if err != nil {
				t.Fatal(err)
			}
			s := sqlstore.New[Doc](db)
			if err := s.Migrate(); err != nil {
				t.Fatal(err)
			}
			return s
		},
	}
	if uri := os.Getenv("INTERLOCUTOR_MONGO_URI"); uri != "" {
		stores["mongo"] = func(t *testing.T) interlocutor.Store[Doc] {
			c, err := mongo.Connect(options.Client().ApplyURI(uri))
			if err != nil {
				t.Fatal(err)
			}
			db := c.Database(fmt.Sprintf("interlocutor_hostile_%d", time.Now().UnixNano()))
			t.Cleanup(func() { _ = db.Drop(context.Background()); _ = c.Disconnect(context.Background()) })
			return mongostore.New[Doc](db.Collection("docs"))
		}
	}
	filters := []string{
		`{"filter":{"meta.x":{"$where":"sleep(1000)"}}}`,
		`{"filter":{"meta.x":{"$gt":1,"a":2}}}`,
		`{"filter":{"data":{"a":{"$ne":1}}}}`,
		`{"filter":{"meta.x":{"$in":[{"$gt":1}]}}}`,
		`{"filter":{"$or":[{"id":"1"}]}}`,
		`{"filter":{"meta.$where":1}}`,
		`{"filter":{"name":{"$eq":{"$gt":1}}}}`,
		`{"filter":{"name":{"$in":[]}}}`,
		`{"filter":{"name":{"$nin":[]}}}`,
		`{"filter":{"name":null}}`,
		`{"filter":{"name":{"$gt":null}}}`,
		`{"filter":{"data":{"a":1}}}`,
		`{"filter":{"meta":{"x":1}}}`,
		`{"filter":{"meta.x":1}}`,
		`{"filter":{"meta.x":{"$gte":1}}}`,
		`{"filter":{"data":[1,2]}}`,
		`{"filter":{"data":"s"}}`,
		`{"filter":{"name":{"$in":["a","b"]},"id":{"$ne":"zz"}}}`,
	}
	for name, mk := range stores {
		t.Run(name, func(t *testing.T) {
			rt := interlocutor.NewRouter()
			rt.Mount(interlocutor.NewResource("docs", mk(t)).AllowAnonymous().SkipAuthorize())
			status(t, do(t, rt, "POST", "/docs", `{"id":"1","name":"n","meta":{"x":1},"data":{"a":1}}`), 201)
			status(t, do(t, rt, "POST", "/docs", `{"id":"2","name":"m","meta":{"x":2},"data":"s"}`), 201)
			for _, f := range filters {
				if w := do(t, rt, "POST", "/docs/filter", f); w.Code >= 500 {
					t.Errorf("%s -> %d %s", f, w.Code, w.Body.String())
				}
			}
			// an injection attempt must not widen the result set
			w := do(t, rt, "POST", "/docs/filter", `{"filter":{"name":{"$ne":"zzz","$where":"1"}}}`)
			if w.Code != 400 {
				t.Errorf("mixed allowed/disallowed operators: %d %s", w.Code, w.Body.String())
			}
		})
	}
}
