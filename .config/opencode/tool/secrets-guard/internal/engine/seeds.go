package engine

// SeedCount reports how many literal seeds the engine holds.
//
// R7: the v0.2.1 daemon was indistinguishable from a healthy one when it had
// loaded ZERO seeds — /v1/health answered ok:true with an empty store, so a
// wrong seed path was silent forever (spike finding 2). This exposes only a
// COUNT, never names or values, so it is safe to log, poll and alert on.
//
// e.seeds is written once in New and only read afterwards, so no lock is
// needed here.
func (e *Engine) SeedCount() int { return len(e.seeds) }
