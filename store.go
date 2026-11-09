package interlocutor

import "context"

// Store is the persistence contract for one record type. Implementations live
// in store/memory, store/sqlstore and store/mongostore; storetest.Run is a
// conformance suite any implementation can be checked against.
//
// Stores receive already-validated input: field names in Filter, Page and
// Patch are real JSON field names of T, and values are already converted to
// the field's Go type (time.Time, uuid.UUID, int64, ...). Stores must still
// treat them as untrusted when building queries (never splice into SQL).
//
// Stores return *Error values (NotFound, Conflict, PreconditionFailed, ...)
// for conditions the client should see; anything else becomes a 500.
type Store[T any] interface {
	// Create inserts v and returns the stored record. The ID is already set
	// unless the ID type is numeric, in which case the store assigns it.
	Create(ctx context.Context, v *T) (*T, error)

	// Get returns the record with the given ID, or NotFound.
	Get(ctx context.Context, id any) (*T, error)

	// Update applies patch to the record and returns the result.
	//
	// patch is keyed by JSON field name; each value replaces that field
	// wholesale (so zero values can be written, unlike struct-based
	// "sparse" updates). If cond is non-nil the update happens only when the
	// existing record matches it, atomically; otherwise PreconditionFailed.
	// A missing record is NotFound.
	Update(ctx context.Context, id any, patch Patch, cond Filter) (*T, error)

	// Delete removes the record and returns it as it was at the moment of
	// deletion, atomically: no concurrent change can fall between the read
	// and the removal. A missing record is NotFound.
	Delete(ctx context.Context, id any) (*T, error)

	// Find returns the records matching filter, honoring paging, sort and
	// field selection in page.
	Find(ctx context.Context, filter Filter, page Page) ([]T, error)
}

// Counter is an optional Store capability that backs the `_count` parameter.
type Counter interface {
	Count(ctx context.Context, filter Filter) (int64, error)
}

// Distincter is an optional Store capability that backs `distinct_field`.
type Distincter interface {
	Distinct(ctx context.Context, field string, filter Filter) ([]any, error)
}

// Patch is a set of field updates keyed by JSON field name.
type Patch map[string]any

// Filter selects records. Keys are JSON field names (dotted paths reach into
// nested structs and maps, where the store supports it). A value is either a
// plain value, meaning equality, or an operator map such as
// {"$gte": 3, "$lt": 9}.
//
// Portable operators: $eq $ne $gt $gte $lt $lte $in $nin.
type Filter map[string]any

// Filter operators.
const (
	OpEq  = "$eq"
	OpNe  = "$ne"
	OpGt  = "$gt"
	OpGte = "$gte"
	OpLt  = "$lt"
	OpLte = "$lte"
	OpIn  = "$in"
	OpNin = "$nin"
)

// Operators is the set of operators every Store must understand.
var Operators = map[string]bool{
	OpEq: true, OpNe: true, OpGt: true, OpGte: true, OpLt: true, OpLte: true, OpIn: true, OpNin: true,
}

// IsOperatorMap reports whether v is an operator map such as {"$in": [...]}.
func IsOperatorMap(v any) (map[string]any, bool) {
	m, ok := v.(map[string]any)
	if !ok || len(m) == 0 {
		return nil, false
	}
	for k := range m {
		if len(k) == 0 || k[0] != '$' {
			return nil, false
		}
	}
	return m, true
}

// Page carries paging, sorting and projection.
type Page struct {
	Index           int      // extra offset within a page
	PageSize        int      // 0 means unlimited
	PageNumber      int      // 1-based; 0 behaves like 1
	Sort            []string // JSON field names; a leading "-" means descending
	CaseInsensitive bool     // compare/sort strings ignoring case
	Select          []string // JSON field names to return; empty means all
}

// Offset is the number of records to skip.
func (p Page) Offset() int {
	off := p.Index
	if p.PageNumber > 1 {
		off += (p.PageNumber - 1) * p.PageSize
	}
	return off
}

// Limit is the maximum number of records to return (0 means unlimited).
func (p Page) Limit() int { return p.PageSize }
