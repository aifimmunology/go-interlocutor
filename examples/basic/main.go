// Command basic serves a CRUD API for widgets from memory.
//
//	go run ./examples/basic
//	curl -XPOST localhost:8080/widgets -d '{"name":"frob","size":3}'
//	curl 'localhost:8080/widgets?size=3&_sort=-name'
//	curl localhost:8080/openapi.json
package main

import (
	"log"
	"net/http"

	"github.com/aifimmunology/go-interlocutor"
	"github.com/aifimmunology/go-interlocutor/store/memory"
)

type Widget struct {
	ID    string `json:"id" interlocutor:"id"`
	Name  string `json:"name" validate:"required" description:"What the widget is called"`
	Size  int    `json:"size"`
	Owner string `json:"owner" validate:"woco"`    // write-once: ignored on update
	ETag  string `json:"etag" interlocutor:"etag"` // enables If-Match / If-None-Match
}

func main() {
	router := interlocutor.NewRouter(interlocutor.WithAPIInfo("Widgets", "1.0.0"))
	router.Mount(
		interlocutor.NewResource("widgets", memory.New[Widget]()).
			Forbid(interlocutor.OpDelete).
			// Demo only: a real service sets Authenticate and Authorize instead.
			AllowAnonymous().SkipAuthorize(),
	)
	log.Fatal(http.ListenAndServe(":8080", router))
}
