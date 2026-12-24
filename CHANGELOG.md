
## 0.37.0 - 2026-12-24

### Added
- Count published records that have submitted edits



## 0.36.0 - 2026-12-24

### Added
- Record when a draft was last saved



## 0.35.0 - 2026-12-24

### Added
- List published records that have submitted edits


### Fixed
- Handle paging past the end of the edited-records list



## 0.34.0 - 2026-12-24

### Added
- Preview marks submissions that need a reject mode



## 0.33.0 - 2026-12-24

### Added
- Preview a combined review decision


### Fixed
- Make the preview refuse what the real review refuses
- Let a preview run under the caller's own record claim



## 0.32.0 - 2026-12-22

### Added
- Snapshot the submitter's display name on submitted versions
- Bump catalog-objects.go to v0.10.0


### Fixed
- Keep the submitter name out of derived copies and resubmit patches



## 0.31.0 - 2026-12-22

### Added
- Count pending submissions per type without reading records



## 0.30.1 - 2026-12-19

### Fixed
- Resolve a volume page's publishers, studios and licenses in batches



## 0.30.0 - 2026-12-18

### Added
- Index contributions by volume and person


### Fixed
- Load list-page metas in one query instead of one per row
- Resolve a contributions page's persons and volumes in batches



## 0.29.0 - 2026-12-11

### Added
- Store staged file digests and keep returned submissions' files



## 0.28.2 - 2026-12-11

### Fixed
- Lease a held plan and report abandoned ones



## 0.28.1 - 2026-12-11

### Fixed
- Compare and plan staged images in combined reviews



## 0.28.0 - 2026-12-11

### Added
- View, hold, and read the outcome of a combined review


### Fixed
- Fence held planning against cancel and keep archived versions archived



## 0.27.2 - 2026-12-10

### Fixed
- Tag releases on push to master



## 0.27.1 - 2026-12-10

### Fixed
- Tag releases from a pull_request_target run



## 0.27.0 - 2026-12-10

### Added
- Hold a submitted volume edit's credits and their base
- Report whether a submitted edit changes credits
- List only the people a submitted edit adds


### Documentation
- Say which version CreditsChanged is read from



## 0.26.0 - 2026-12-09

### Added
- List unfinished bundle plans



## 0.25.1 - 2026-12-09

### Fixed
- Let a bundle resume its own steps and remove a returned entry



## 0.25.0 - 2026-12-08

### Added
- Store credits on a pending new volume
- Read a volume version's stored link ids
- Claim and record a bundle accept
- Claim a whole record with a lease
- Exclude record claims and combined reviews


### Fixed
- Return a volume version's pending credits
- Claimed submissions can't be resubmitted; release bundles by token
- Claim a record to resume an interrupted combined review



## 0.24.0 - 2026-12-04

### Added
- List a submitter's returned and closed submissions
- Include accepted submissions in the decided list


### Fixed
- Hide only derived versions, not submissions a review points at



## 0.23.0 - 2026-12-04

### Added
- Read a user's drafts, including recently expired ones



## 0.22.0 - 2026-12-04

### Added
- Refuse a volume version that repeats a tag name or a property name and value
- Read a record with current_version 0 as not found for all five types
- Add pending create and first-publication accept
- Paged pending queries, reference lookup, name matches
- Conditional review claims on submitted versions
- Merge volume link edits against a stored base with reviewer vetoes
- Count slots by open submission ID
- Return, pull back, withdraw and resubmit submissions
- Draft reservations and slot counts by slot ID
- Combined review model for edits of published records
- Apply a combined review with a stored, resumable plan


### Fixed
- Replace the version number, not any 99, in the retract message comparison
- Harden pending create and first-publication accept
- Keep pending name matches owner-scoped under collation
- Check cursor close in name match lint
- Harden claim rollback, conditional first-publication pointer move
- Apply link vetoes on first publication and guard the volume pointer move
- Order volume accept writes so a crash or lost race leaves one live version
- Finish and clean up interrupted volume accepts without orphans
- Hide the submission ID from non-owners
- Return the submission ID on version reads and clean up test records
- Make resubmit safe against concurrent withdraw and repeat
- Resubmit touches only its own child version
- Reserve the resubmit version number before inserting
- Drop a resubmit reservation whose number another version took
- Verify the slot a draft carries and recount on submit
- Make a draft reservation single-use when submitting
- Give a draft claim a lease and a token
- Promote a combined-review submission only when its content is the result
- Don't promote a combined-review submission that changed nothing
- Hold the derived version number and fence cancel against commit
- Claim again before the commit on resume and break number ties
- Resume a promoted review that crashed after the submission went live
- Refuse an accept that applies nothing, and unselected staged images
- Report a conflicted staged image



## 0.21.2 - 2026-12-01

### Fixed
- Search and index tag names



## 0.21.1 - 2026-11-29

### Fixed
- Scope version reads to the caller
- Check ownership before state on retract



## 0.21.0 - 2026-11-26

### Added
- Remove and block references to deleted game systems


### Documentation
- Add the feature work checkpoint pointer



## 0.20.5 - 2026-11-25

### Fixed
- Break created_at ties on record ID in stats most-recent



## 0.20.4 - 2026-11-24

### Fixed
- Exclude soft-deleted records from list totals, pages, and stats
- Pick the newest record with a live version for stats



## 0.20.3 - 2026-11-23

### Fixed
- Set audit fields directly on catalog value objects
- Bump catalog-objects.go to v0.6.1



## 0.20.2 - 2026-11-22

### Fixed
- Push entity search matching into Mongo



## 0.20.1 - 2026-09-09

### Fixed
- Escape the q search term before building its $regex



## 0.20.0 - 2026-09-09

### Added
- Add query-layer Count<Entity> for list-response totals


### Changed
- Remove unused SearchVolumes / volumeSearchScanLimit


### Fixed
- Make sort=-field sort descending



## 0.19.0 - 2026-09-08

### Added
- Push list filter/sort/search down to the query layer



## 0.18.1 - 2026-09-08

### Fixed
- Accept game-systems-api's /systems envelope response



## 0.18.0 - 2026-09-06

### Added
- Add GetVolumeTags tag-cloud aggregation



## 0.17.1 - 2026-09-05

### Fixed
- Use CountDocuments for stats, add state+submitted_at index



## 0.17.0 - 2026-09-03

### Added
- Stamp updated_at/updated_by on meta mutations, soft delete, and creates



## 0.16.0 - 2026-09-02

### Added
- Store and sync denormalized system titles


### Fixed
- Cap SearchVolumes scan at 500, not 5000



## 0.15.0 - 2026-08-29

### Added
- Add SearchVolumes for title substring search


### Changed
- Update gamesystems references to game-systems



## 0.14.2 - 2026-08-23

### Fixed
- Single role per contribution



## 0.14.1 - 2026-08-21

### Fixed
- Batch-resolve system references for QueryVolumes instead of per-volume calls



## 0.14.0 - 2026-08-21

### Added
- Add SearchPersons for name-substring search
- Extend name-substring search to publishers, studios, licenses, systems



## 0.13.0 - 2026-08-21

### Added
- Add QuerySystems, backing catalog-api's missing /systems list route



## 0.12.0 - 2026-08-20

### Added
- Resolve game systems via gamesystems-api instead of internal storage



## 0.11.0 - 2026-08-20

### Added
- Filter deleted entities from Query*/List*, add SoftDelete/Restore



## 0.10.0 - 2026-08-19

### Added
- Add per-entity-type count/most-recent stats



## 0.9.0 - 2026-08-19

### Added
- Add GetCatalogStats aggregate (total volume count, most recent update)



## 0.8.2 - 2026-08-18

### Fixed
- Default QueryVolumes to title sort so editing a volume can't evict it



## 0.8.1 - 2026-08-18

### Fixed
- Convert publisher/studio/license website to/from the new string VO field



## 0.8.0 - 2026-08-18

### Added
- Add ListPendingStagedAssetIds for reclaim job cross-check



## 0.7.0 - 2026-08-18

### Added
- Meta+version data access for publisher/studio/person/license/system
- Add .DS_Store to gitignore



## 0.6.0 - 2026-08-14


## 0.6.0 - 2026-08-14

### Added
- Rewrite volume data access around meta+version model
- Add volume migration backfill



## 0.5.0 - 2026-08-12

### Added
- Add write path for publisher, studio, person, and license



## 0.4.0 - 2026-08-12

### Added
- Wire CoverAssetId/SampleAssetIds through Add/Update/GetVolume



## 0.3.0 - 2026-08-12

### Added
- Wire Format field through Add/Update/GetVolume



## 0.2.0 - 2026-08-12

### Added
- Add write path (Add/Delete/QueryByVolume)



## 0.1.1 - 2026-08-12

### Fixed
- Use pointer-slice relationship VOs after catalog-objects.go v0.0.197



## 0.1.0 - 2026-08-11

### Added
- Implement UpdateVolume


### Documentation
- Update README


### Fixed
- Repair broken volume insert path and N+1 query bug across all entities (#3)


## 0.0.1 - 2024-10-31

# Changelog

All notable changes to this project will be documented in this file.

## 0.0.21 - 2026-07-23

### Documentation
- Update README

### Fixed
- Repair broken volume insert path and N+1 query bug across all entities (#3)

## [Unreleased]

### Added

- CONTRIBUTING.md, CODE_OF_CONDUCT.md, AGENTS.md/CLAUDE.md repo scaffolding.
- MongoDB service in the PR workflow so `go test` can actually run against a live database on
  PRs (it previously only ran on push to `develop`).

### Fixed

- **CI has been red on develop for at least the last 5 runs.** Root cause: `AddVolume` never
  set `models.Volume.ID` before insert, so MongoDB stored a literal empty-string `_id` instead
  of a generated one. `database.Insert`'s type-asserted return then silently produced the
  all-zero ObjectID, which the test suite had (incorrectly) hardcoded as the expected ID.
  `AddVolume` now generates and assigns a proper ObjectID hex string before inserting, and
  returns that value directly instead of trusting `database.Insert`'s return (which can't
  recognize a non-`primitive.ObjectID` `_id` type).
- **Every `GetX` function queried by a mismatched BSON type.** Each parsed the caller's ID into
  a `primitive.ObjectID` and passed it to `database.Get[T]`, which filters on `{_id:
  <ObjectID>}` - but every model's `_id` is stored as a plain string, so the filter never
  matched and lookups by ID silently returned not-found. Switched every `GetX` to filter on the
  raw string ID via `database.Query` instead.
- **N+1 query bug across every entity's `QueryX` function** (Contribution, License, Person,
  Publisher, Review, Studio, System, Volume): each queried a page of documents, discarded them,
  then re-fetched every item individually by ID to build its VO - doubling database round
  trips on every list/search request. Each `GetX` now delegates to a shared `xModelToVO`
  converter that `QueryX` calls directly on the already-fetched models.
- Rewrote `volume_test.go` to seed its own fixture per test instead of depending on
  execution-order side effects and a hardcoded ID that only "worked" because of the bug above.
- Bumped `golang.org/x/crypto`, `golang.org/x/net`, `go.opentelemetry.io/otel*`, and
  `google.golang.org/grpc`, resolving 18 open Dependabot alerts (10 critical, 3 high).
- Dropped the PR workflow's `golint` step (unconditionally broken - pulls a transitive dep
  requiring Go >=1.25).
- Bumped dependencies to real tagged releases: common.go v0.0.16, mongodb.go v0.0.193,
  api-core.go v0.0.436, model-core.go v0.0.173, catalog-objects.go v0.0.196.

### Known gaps (not addressed in this pass)

- `UpdateVolume` and `DeleteVolume` are unimplemented stubs (`// TODO`).
- Contribution, License, Person, Publisher, Review, Studio, and System have no
  Add/Update/Delete functions at all - read-only today. Implementing full CRUD for these is a
  feature-development task, out of scope for this scaffolding/hardening pass.
