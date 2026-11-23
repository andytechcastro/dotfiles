// Package leaf is INTENTIONALLY dirty for usecase→adapter and usecase→handler
// edges (application → infrastructure/api), plus a legal inward import.
package leaf

import (
	_ "hexfixture/internal/api/leaf"
	_ "hexfixture/internal/domain/pure" // legal: inward
	_ "hexfixture/internal/infrastructure/leaf"
)
