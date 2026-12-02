//go:build !linux

package backup

import "context"

func ReadManagedCatalog(context.Context, CatalogQuery) (Catalog, error) {
	return Catalog{}, ErrManagedRepository
}
