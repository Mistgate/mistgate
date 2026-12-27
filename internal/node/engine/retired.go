package engine

// DrainRetired is the part of Collect about the credentials an engine has dropped: flush takes the counters of each, and those that held
// says may still count come back, for the next Collect. held is asked first: what is counted between the two calls then waits for the next
// Collect. The other way round a session that counts its last bytes and ends in between would leave them behind.
//
// The list comes back as a new one, the old one is not changed.
func DrainRetired[T any](retired []T, held func(T) bool, flush func(T)) []T {
	var kept []T
	for _, cs := range retired {
		if held(cs) {
			kept = append(kept, cs)
		}
		flush(cs)
	}
	return kept
}
