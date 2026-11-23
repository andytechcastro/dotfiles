// Package leaf is the composition root: it may import anything. All edges
// here must be legal. It must not import packages that (transitively) import
// it, or `go list` would report an import cycle — hence domain/pure and
// usecase/alt only.
package leaf

import (
	_ "hexfixture/internal/domain/pure"
	_ "hexfixture/internal/usecase/alt"
)
