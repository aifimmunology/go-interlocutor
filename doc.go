// Package interlocutor turns a Go struct and a Store into a REST API.
//
//	type Widget struct {
//	    ID   string `json:"id" interlocutor:"id"`
//	    Name string `json:"name" validate:"required"`
//	    ETag string `json:"etag" interlocutor:"etag"`
//	}
//
//	router := interlocutor.NewRouter()
//	router.Mount(interlocutor.NewResource("widgets", memory.New[Widget]()).
//	    Authenticate(authn).  // who is calling? failures are 401
//	    Authorize(authz))     // may they do this? failures are 403
//	http.ListenAndServe(":8080", router)
//
// This serves, with JSON bodies and errors:
//
//	GET    /widgets            list, filter, sort, page (query-string parameters)
//	POST   /widgets            create
//	GET    /widgets/{id}       read (ETag / If-None-Match)
//	PUT    /widgets/{id}       sparse update (If-Match for optimistic locking)
//	DELETE /widgets/{id}       delete
//	POST   /widgets/filter     structured query: {"filter": {"size": {"$gt": 3}}}
//	GET    /openapi.json       generated OpenAPI 3 document
//	GET    /ping
//
// # Record types
//
// T must be a struct with an ID field, marked `interlocutor:"id"` or named ID with
// the JSON name "id". The ID may be a string, an integer, or anything that
// implements encoding.TextMarshaler/TextUnmarshaler (such as uuid.UUID). String
// and UUID IDs are generated when absent. An optional `interlocutor:"etag"` string
// field is regenerated on every write and drives conditional requests.
//
// Struct tags:
//
//	validate:"required"   non-zero on create (also checked in nested structs)
//	validate:"woco"       write once, on create: dropped from updates
//	validate:"-"          skip validation of this field and its children
//	description:"..."     documentation in the OpenAPI schema
//
// # Secure by default
//
// A Resource refuses every request until you have said how it is protected:
// without an Authenticate hook it answers 401, and without an Authorize hook
// it answers 403, each with a message naming the missing call. To serve
// requests without a gate you must write the opt-out yourself:
// AllowAnonymous() and/or SkipAuthorize().
//
// # Customizing
//
// Resource has chainable methods: Forbid, Authenticate, Authorize,
// AllowAnonymous, SkipAuthorize, Preprocess, Postprocess, AfterDelete,
// Validate, StoreFunc, Use and Handle. Records may implement Validate,
// ValidateCreate and ValidateUpdate. For deeper changes, wrap a Store: it is a
// small interface.
//
// # Stores
//
// store/memory, store/sqlstore (GORM) and store/mongostore (official driver)
// ship with the module. Any Store can be checked with storetest.Run.
package interlocutor
