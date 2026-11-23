// Package leaf is INTENTIONALLY dirty for the infrastructure → api edge,
// plus a legal inward import.
package leaf

import (
	_ "hexfixture/internal/api/leaf"
	_ "hexfixture/internal/domain/pure" // legal: inward
)
