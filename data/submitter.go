package data

import "context"

type submitterKey struct{}

type submitterInfo struct{ userID, name string }

// WithSubmitter records who is acting on this request and their display name, so the versions
// the request submits carry the name as a snapshot next to submitted_by. The name comes from the
// caller's own profile; catalog-data never looks it up itself.
func WithSubmitter(c context.Context, userID, name string) context.Context {
	return context.WithValue(c, submitterKey{}, submitterInfo{userID, name})
}

// submitterNameFor is the snapshot name for a version submitted by submittedBy: the request's
// name only when it belongs to that same user, so a system write or a version stamped for
// someone else never gets the caller's name.
func submitterNameFor(c context.Context, submittedBy string) string {
	info, ok := c.Value(submitterKey{}).(submitterInfo)
	if !ok || submittedBy == "" || info.userID != submittedBy {
		return ""
	}
	return info.name
}
