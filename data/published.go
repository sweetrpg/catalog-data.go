package data

// isPublished reports whether a record's current_version pointer names a published version. A
// record a submitter created holds 0 until a reviewer publishes it, and every public read treats
// that as not found. List, count, and stats select by version state, so they never see it.
func isPublished(currentVersion int) bool {
	return currentVersion > 0
}
