package sqlstore_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/aifimmunology/go-interlocutor"
	"github.com/aifimmunology/go-interlocutor/store/sqlstore"
	"github.com/aifimmunology/go-interlocutor/storetest"
	"github.com/glebarez/sqlite"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// SQLite always runs. Set INTERLOCUTOR_MYSQL_DSN and/or INTERLOCUTOR_POSTGRES_DSN to run
// the same suite against those servers, e.g.
//
//	INTERLOCUTOR_MYSQL_DSN='root@tcp(127.0.0.1:3306)/interlocutor_test?parseTime=true'
//	INTERLOCUTOR_POSTGRES_DSN='postgres://postgres:pw@127.0.0.1:5432/interlocutor_test'
func TestConformance(t *testing.T) {
	cfg := &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)}
	run := func(name string, open func() (*gorm.DB, error)) {
		t.Run(name, func(t *testing.T) {
			storetest.Run(t, func(t *testing.T) interlocutor.Store[storetest.Item] {
				db, err := open()
				if err != nil {
					t.Fatal(err)
				}
				// each case starts from an empty table
				if err := db.Migrator().DropTable(&storetest.Item{}); err != nil {
					t.Fatal(err)
				}
				s := sqlstore.New[storetest.Item](db)
				if err := s.Migrate(); err != nil {
					t.Fatal(err)
				}
				return s
			})
		})
	}
	n := 0
	run("sqlite", func() (*gorm.DB, error) {
		n++
		return gorm.Open(sqlite.Open(fmt.Sprintf("file:t%d?mode=memory&cache=shared", n)), cfg)
	})
	if dsn := os.Getenv("INTERLOCUTOR_MYSQL_DSN"); dsn != "" {
		run("mysql", func() (*gorm.DB, error) { return gorm.Open(mysql.Open(dsn), cfg) })
	}
	if dsn := os.Getenv("INTERLOCUTOR_POSTGRES_DSN"); dsn != "" {
		run("postgres", func() (*gorm.DB, error) { return gorm.Open(postgres.Open(dsn), cfg) })
	}
}
