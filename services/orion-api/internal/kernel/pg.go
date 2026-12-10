package kernel

import (
	"errors"

	"github.com/jackc/pgx/v5"
)

// isPgMissingRow reports whether err is pgx's "no rows" result, possibly
// wrapped by a service with context such as "provider not found".
func isPgMissingRow(err error) bool {
	return errors.Is(err, pgx.ErrNoRows)
}
