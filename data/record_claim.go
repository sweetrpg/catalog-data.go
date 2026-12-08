package data

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sweetrpg/common.go/logging"
	"github.com/sweetrpg/mongodb.go/database"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// A record claim is exclusive over a whole record, where a review claim covers one version. A
// caller that overwrites files shared by a record's versions, such as a volume's live images,
// takes it first, validates under it, copies, writes, and releases it. That holds for single,
// bundle, and combined accepts and for an editor's direct finalize.
//
// It excludes a combined review of the record under another token, in both directions. Otherwise
// it is advisory: the accept and update functions don't check it, so every such caller must.

const recordClaimCollection = "record_claims"

// RecordClaimLease is how long a record claim lasts without renewal. A holder that crashes
// blocks the record no longer than this; a holder that may run longer renews, and must stop if
// renewal fails. A review claim left on a version is separate and stays until cancelled.
const RecordClaimLease = 5 * time.Minute

type recordClaim struct {
	ID        string    `bson:"_id"`
	Token     string    `bson:"token"`
	By        string    `bson:"by"`
	ExpiresAt time.Time `bson:"expires_at"`
}

func recordClaimID(entityType, recordID string) (string, error) {
	if _, ok := reviewCollections[entityType]; !ok {
		return "", fmt.Errorf("unknown entity type %q", entityType)
	}
	if recordID == "" {
		return "", errors.New("a record id is required")
	}
	return entityType + "/" + recordID, nil
}

// ClaimRecord claims a record and returns the claim's token. While another holder's lease runs
// it is ErrReviewInProgress. Under ContextWithClaim the claim takes that token, so a resumed
// holder gets its own claim back.
func ClaimRecord(c context.Context, entityType, recordID, by string) (string, error) {
	if _, err := recordClaimID(entityType, recordID); err != nil {
		return "", err
	}
	token := heldClaim(c)
	if token == "" {
		token = primitive.NewObjectID().Hex()
	}
	return takeRecordClaim(c, entityType, recordID, by, token, bson.E{Key: "$or", Value: bson.A{
		bson.D{{Key: "expires_at", Value: bson.D{{Key: "$lte", Value: time.Now()}}}},
		bson.D{{Key: "token", Value: token}},
	}})
}

// ClaimRecordForResume claims a record whose combined review was interrupted, under the stored
// plan's token, so the caller can copy files before ResumeCombinedReview. Release or renew with
// the returned token. Unlike ClaimRecord it never joins a live lease, even one under that token:
// the original caller or another resumer may still be writing, so it is ErrReviewInProgress
// until the lease ends. With no plan it is ErrNoCombinedPlan.
func ClaimRecordForResume(c context.Context, entityType, recordID, by string) (string, error) {
	if _, err := recordClaimID(entityType, recordID); err != nil {
		return "", err
	}
	plan, _, err := findPlan(c, entityType, recordID)
	if err != nil {
		return "", err
	}
	return takeRecordClaim(c, entityType, recordID, by, plan.ClaimToken,
		bson.E{Key: "expires_at", Value: bson.D{{Key: "$lte", Value: time.Now()}}})
}

// takeRecordClaim writes the claim if there is none or the one there matches takeable.
func takeRecordClaim(c context.Context, entityType, recordID, by, token string, takeable bson.E) (string, error) {
	id, now := entityType+"/"+recordID, time.Now()
	// The upsert inserts when there is no claim. A claim that isn't takeable doesn't match the
	// filter, so the insert collides on _id.
	_, err := database.Db.Collection(recordClaimCollection).UpdateOne(c,
		bson.D{{Key: "_id", Value: id}, takeable},
		bson.D{{Key: "$set", Value: bson.D{{Key: "token", Value: token}, {Key: "by", Value: by},
			{Key: "expires_at", Value: now.Add(RecordClaimLease)}}}},
		options.Update().SetUpsert(true))
	if mongo.IsDuplicateKeyError(err) {
		return "", fmt.Errorf("%s %s: %w", entityType, recordID, ErrReviewInProgress)
	}
	if err != nil {
		return "", err
	}
	if err := checkNoOtherCombinedPlan(c, entityType, recordID, token); err != nil {
		return "", errors.Join(err, ReleaseRecordClaim(context.WithoutCancel(c), entityType, recordID, token))
	}
	return token, nil
}

// checkNoOtherCombinedPlan is ErrReviewInProgress while a combined review under another token
// holds the record.
func checkNoOtherCombinedPlan(c context.Context, entityType, recordID, token string) error {
	n, err := database.Db.Collection(combinedPlanCollection).CountDocuments(c, bson.D{{Key: "type", Value: entityType},
		{Key: "record_id", Value: recordID}, {Key: "claim_token", Value: bson.D{{Key: "$ne", Value: token}}}})
	if err == nil && n > 0 {
		err = fmt.Errorf("%s %s: %w", entityType, recordID, ErrReviewInProgress)
	}
	return err
}

// checkNoOtherRecordClaim is ErrReviewInProgress while another token's record claim is live.
func checkNoOtherRecordClaim(c context.Context, entityType, recordID, token string) error {
	n, err := database.Db.Collection(recordClaimCollection).CountDocuments(c, bson.D{{Key: "_id", Value: entityType + "/" + recordID},
		{Key: "token", Value: bson.D{{Key: "$ne", Value: token}}}, {Key: "expires_at", Value: bson.D{{Key: "$gt", Value: time.Now()}}}})
	if err == nil && n > 0 {
		err = fmt.Errorf("%s %s: %w", entityType, recordID, ErrReviewInProgress)
	}
	return err
}

// RenewRecordClaim restarts the lease. ErrReviewInProgress means the claim is no longer the
// token's: it expired or was cancelled, and the holder must stop writing.
func RenewRecordClaim(c context.Context, entityType, recordID, token string) error {
	id, err := recordClaimID(entityType, recordID)
	if err != nil {
		return err
	}
	now := time.Now()
	res, err := database.Db.Collection(recordClaimCollection).UpdateOne(c,
		bson.D{{Key: "_id", Value: id}, {Key: "token", Value: token}, {Key: "expires_at", Value: bson.D{{Key: "$gt", Value: now}}}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "expires_at", Value: now.Add(RecordClaimLease)}}}})
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return fmt.Errorf("%s %s: %w", entityType, recordID, ErrReviewInProgress)
	}
	return nil
}

// ReleaseRecordClaim releases the token's claim. A claim another holder has since taken is left
// alone, so releasing late is safe.
func ReleaseRecordClaim(c context.Context, entityType, recordID, token string) error {
	id, err := recordClaimID(entityType, recordID)
	if err != nil {
		return err
	}
	_, err = database.Db.Collection(recordClaimCollection).DeleteOne(c,
		bson.D{{Key: "_id", Value: id}, {Key: "token", Value: token}})
	return err
}

// CancelRecordClaim removes whoever's claim a record holds, and reports whether there was one.
// The caller must be a reviewer; this layer does not check.
func CancelRecordClaim(c context.Context, entityType, recordID, cancelledBy string) (bool, error) {
	id, err := recordClaimID(entityType, recordID)
	if err != nil {
		return false, err
	}
	var before recordClaim
	err = database.Db.Collection(recordClaimCollection).FindOneAndDelete(c, bson.D{{Key: "_id", Value: id}}).Decode(&before)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	logging.Logger.Warn("record claim cancelled", "type", entityType, "record", recordID,
		"cancelled_by", cancelledBy, "held_by", before.By)
	return true, nil
}
