package iteminternal

import "sync/atomic"

// CatalogueRevision is incremented after every change to the creative inventory and recipe registries, so that data
// derived from them can be cached.
var CatalogueRevision atomic.Uint64
