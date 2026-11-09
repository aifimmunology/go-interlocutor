package mongostore_test

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/aifimmunology/go-interlocutor"
	"github.com/aifimmunology/go-interlocutor/store/mongostore"
	"github.com/aifimmunology/go-interlocutor/storetest"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Set INTERLOCUTOR_MONGO_URI (e.g. mongodb://localhost:27017) to run against a real
// server; otherwise the test is skipped.
func TestConformance(t *testing.T) {
	uri := os.Getenv("INTERLOCUTOR_MONGO_URI")
	if uri == "" {
		t.Skip("INTERLOCUTOR_MONGO_URI not set")
	}
	client, err := mongo.Connect(options.Client().ApplyURI(uri).SetServerSelectionTimeout(3 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Disconnect(context.Background()) })
	n := 0
	storetest.Run(t, func(t *testing.T) interlocutor.Store[storetest.Item] {
		n++
		db := client.Database(fmt.Sprintf("interlocutor_test_%d", time.Now().UnixNano()))
		t.Cleanup(func() { _ = db.Drop(context.Background()) })
		return mongostore.New[storetest.Item](db.Collection("items"))
	})
}
