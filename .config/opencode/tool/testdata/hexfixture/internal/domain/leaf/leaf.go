// Package leaf is INTENTIONALLY dirty: it produces 3 of the 6 forbidden
// edges the checker must flag (domain → application/infrastructure/api).
package leaf

import (
	_ "fmt" // stdlib: legal

	_ "hexfixture/internal/api/leaf"
	_ "hexfixture/internal/application/leaf"
	_ "hexfixture/internal/infrastructure/leaf"
)
