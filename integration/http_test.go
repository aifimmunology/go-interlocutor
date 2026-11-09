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
	"github.com/aifimmunology/go-interlocutor/storetest"
	"github.com/glebarez/sqlite"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The HTTP layer converts query/body values to typed values before they reach
// a store. These tests drive the same requests through every real store to
// make sure that conversion works end to end, not just against the memory
// store.
func TestHTTPAgainstEveryStore(t *testing.T) {
	stores := map[string]func(t *testing.T) interlocutor.Store[storetest.Item]{
		"memory": func(t *testing.T) interlocutor.Store[storetest.Item] { return memory.New[storetest.Item]() },
		"sql": func(t *testing.T) interlocutor.Store[storetest.Item] {
			db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:http%d?mode=memory&cache=shared", time.Now().UnixNano())),
				&gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
			if err != nil {
				t.Fatal(err)
			}
			s := sqlstore.New[storetest.Item](db)
			if err := s.Migrate(); err != nil {
				t.Fatal(err)
			}
			return s
		},
	}
	if uri := os.Getenv("INTERLOCUTOR_MONGO_URI"); uri != "" {
		stores["mongo"] = func(t *testing.T) interlocutor.Store[storetest.Item] {
			c, err := mongo.Connect(options.Client().ApplyURI(uri))
			if err != nil {
				t.Fatal(err)
			}
			db := c.Database(fmt.Sprintf("interlocutor_http_%d", time.Now().UnixNano()))
			t.Cleanup(func() { _ = db.Drop(context.Background()); _ = c.Disconnect(context.Background()) })
			return mongostore.New[storetest.Item](db.Collection("items"))
		}
	}
	for name, mk := range stores {
		t.Run(name, func(t *testing.T) {
			rt := interlocutor.NewRouter()
			rt.Mount(interlocutor.NewResource("items", mk(t)).AllowAnonymous().SkipAuthorize())
			for _, b := range []string{
				`{"name":"apple","quantity":5,"price":1.5,"active":true,"created":"2024-01-01T00:00:00Z"}`,
				`{"name":"Banana","quantity":10,"price":0.25,"created":"2024-01-02T00:00:00Z"}`,
				`{"name":"cherry","quantity":10,"price":9,"active":true,"created":"2024-01-03T00:00:00Z"}`,
			} {
				status(t, do(t, rt, "POST", "/items", b), 201)
			}
			got := func(url string) string {
				w := do(t, rt, "GET", url, "")
				status(t, w, 200)
				var out []string
				for _, i := range decode[[]storetest.Item](t, w) {
					out = append(out, i.Name)
				}
				return fmt.Sprint(out)
			}
			for url, want := range map[string]string{
				"/items?_sort=name&case_insensitive=true":                           "[apple Banana cherry]",
				"/items?quantity=10&_sort=-price":                                   "[cherry Banana]",
				"/items?active=true&_sort=price":                                    "[apple cherry]",
				"/items?created=2024-01-02T00:00:00Z":                               "[Banana]",
				"/items?price=1.5":                                                  "[apple]",
				"/items?_sort=name&case_insensitive=true&page_size=1&page_number=3": "[cherry]",
			} {
				if g := got(url); g != want {
					t.Errorf("%s: got %s want %s", url, g, want)
				}
			}
			w := do(t, rt, "POST", "/items/filter?_sort=created", `{"filter":{"created":{"$gte":"2024-01-02T00:00:00Z"},"quantity":{"$in":[10,99]}}}`)
			status(t, w, 200)
			if items := decode[[]storetest.Item](t, w); len(items) != 2 || items[0].Name != "Banana" {
				t.Errorf("filter endpoint: %+v", items)
			}
			if c := decode[map[string]int](t, do(t, rt, "GET", "/items?_count=true&quantity=10", ""))["count"]; c != 2 {
				t.Errorf("count = %d", c)
			}

			// optimistic concurrency end to end
			list := decode[[]storetest.Item](t, do(t, rt, "GET", "/items?name=apple", ""))
			it := list[0]
			status(t, do(t, rt, "PUT", "/items/"+it.ID, `{"quantity":0}`, "If-Match", `"stale"`), 412)
			w = do(t, rt, "PUT", "/items/"+it.ID, `{"quantity":0,"active":false}`, "If-Match", `"`+it.ETag+`"`)
			status(t, w, 200)
			if u := decode[storetest.Item](t, w); u.Quantity != 0 || u.Active || u.ETag == it.ETag || u.Name != "apple" {
				t.Errorf("update: %+v", u)
			}
			status(t, do(t, rt, "DELETE", "/items/"+it.ID, ""), 204)
			status(t, do(t, rt, "GET", "/items/"+it.ID, ""), 404)
		})
	}
}
