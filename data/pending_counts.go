package data

import (
	"context"
	"sync"

	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
)

// PendingCounts is how many never-published submissions of each type await review.
type PendingCounts struct {
	Volume    int64
	Publisher int64
	Studio    int64
	Person    int64
	License   int64
}

// CountPending counts the pending new submissions of every type the reader may see, with one
// count per type run in parallel and no records read. A reviewer counts every submitter; anyone
// else only their own, and a reader with no ID gets ErrSubmitterRequired.
func CountPending(c context.Context, reader VersionReader) (PendingCounts, error) {
	filter, err := reader.pendingNewFilter(nil)
	if err != nil {
		return PendingCounts{}, err
	}
	var out PendingCounts
	targets := []struct {
		collection string
		into       *int64
	}{
		{volumeVersionCollection, &out.Volume},
		{publisherVersionCollection, &out.Publisher},
		{studioVersionCollection, &out.Studio},
		{personVersionCollection, &out.Person},
		{licenseVersionCollection, &out.License},
	}
	errs := make([]error, len(targets))
	var wg sync.WaitGroup
	for i, target := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			*target.into, errs[i] = database.Db.Collection(target.collection).CountDocuments(c, cloneFilter(filter))
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return PendingCounts{}, err
		}
	}
	return out, nil
}

// cloneFilter copies a filter so each concurrent query owns its own.
func cloneFilter(filter bson.D) bson.D {
	return append(bson.D(nil), filter...)
}
