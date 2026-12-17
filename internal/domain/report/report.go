// Package report is the Report aggregate: a reader flags a post, comment or
// user, and a moderator resolves it.
package report

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/shared/ddd"
	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/shared/errs"
)

type TargetType string

const (
	Post    TargetType = "post"
	Comment TargetType = "comment"
	User    TargetType = "user"
)

type Status string

const (
	Open      Status = "open"
	Actioned  Status = "actioned"
	Dismissed Status = "dismissed"
)

// Reasons a reader can pick.
var Reasons = map[string]bool{
	"spam": true, "harassment": true, "hate": true, "violence": true,
	"sexual": true, "misinformation": true, "copyright": true, "other": true,
}

const (
	maxNote = 1000
	// MaxOpenPerReporter caps open reports per reader against report spam.
	MaxOpenPerReporter = 20
)

type Filed struct {
	ReportID, ReporterID, TargetID int64
	TargetType                     TargetType
	Reason                         string
}

func (Filed) EventName() string { return "moderation.report.filed" }

type Resolved struct {
	ReportID, ResolvedBy int64
	Resolution           string
	TargetType           TargetType
	TargetID, OwnerID    int64
	Remove               bool
}

func (Resolved) EventName() string { return "moderation.report.resolved" }

type Report struct {
	ddd.AggregateRoot
	id, reporterID, targetID, ownerID int64
	targetType                        TargetType
	reason, note, resolution          string
	status                            Status
	resolvedBy                        int64
	createdAt                         time.Time
	resolvedAt                        *time.Time
}

// File creates an open report. ownerID is who wrote the target.
func File(id, reporterID int64, tt TargetType, targetID, ownerID int64, reason, note string, now time.Time) (*Report, error) {
	switch tt {
	case Post, Comment, User:
	default:
		return nil, errs.Invalid("report.target_invalid", "unknown target type")
	}
	if targetID <= 0 {
		return nil, errs.Invalid("report.target_required", "target is required")
	}
	if !Reasons[reason] {
		return nil, errs.Invalid("report.reason_invalid", "unknown reason")
	}
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > maxNote {
		return nil, errs.Invalid("report.note_too_long", "note is too long")
	}
	if reason == "other" && note == "" {
		return nil, errs.Invalid("report.note_required", "describe the problem")
	}
	if ownerID == reporterID {
		return nil, errs.Invalid("report.self", "you cannot report yourself")
	}
	r := &Report{id: id, reporterID: reporterID, targetType: tt, targetID: targetID, ownerID: ownerID,
		reason: reason, note: note, status: Open, createdAt: now}
	r.Record(Filed{ReportID: id, ReporterID: reporterID, TargetType: tt, TargetID: targetID, Reason: reason})
	return r, nil
}

// Resolve closes an open report. A moderator cannot judge a report about
// themselves; an admin (who could remove the content anyway) can. remove (only with actioned, not for user reports) asks the
// owning service to delete the post or comment.
func (r *Report) Resolve(by int64, admin, actioned, remove bool, resolution string, now time.Time) error {
	if r.status != Open {
		return errs.Conflict("report.closed", "report is already resolved")
	}
	if by == r.ownerID && !admin {
		return errs.Forbidden("report.own_case", "you cannot resolve a report about yourself")
	}
	if remove && (!actioned || r.targetType == User) {
		return errs.Invalid("report.remove_invalid", "only an actioned post or comment report can remove content")
	}
	resolution = strings.TrimSpace(resolution)
	if utf8.RuneCountInString(resolution) > maxNote {
		return errs.Invalid("report.resolution_too_long", "resolution is too long")
	}
	r.status, r.resolvedBy, r.resolution, r.resolvedAt = Dismissed, by, resolution, &now
	if actioned {
		r.status = Actioned
	}
	r.Record(Resolved{ReportID: r.id, ResolvedBy: by, Resolution: string(r.status) + ": " + resolution,
		TargetType: r.targetType, TargetID: r.targetID, OwnerID: r.ownerID, Remove: remove})
	return nil
}

// AnonymizeReporter drops the reporter on purge; the report stays for the record.
func (r *Report) AnonymizeReporter() { r.reporterID = 0 }

func (r *Report) ID() int64              { return r.id }
func (r *Report) ReporterID() int64      { return r.reporterID }
func (r *Report) TargetType() TargetType { return r.targetType }
func (r *Report) TargetID() int64        { return r.targetID }
func (r *Report) OwnerID() int64         { return r.ownerID }
func (r *Report) Reason() string         { return r.reason }
func (r *Report) Note() string           { return r.note }
func (r *Report) Status() Status         { return r.status }
func (r *Report) Resolution() string     { return r.resolution }
func (r *Report) ResolvedBy() int64      { return r.resolvedBy }
func (r *Report) CreatedAt() time.Time   { return r.createdAt }
func (r *Report) ResolvedAt() *time.Time { return r.resolvedAt }

// Snapshot is the stored form.
type Snapshot struct {
	ID, ReporterID, TargetID, OwnerID, ResolvedBy, Version int64
	TargetType                                             TargetType
	Reason, Note, Resolution                               string
	Status                                                 Status
	CreatedAt                                              time.Time
	ResolvedAt                                             *time.Time
}

func Rehydrate(s Snapshot) *Report {
	r := &Report{id: s.ID, reporterID: s.ReporterID, targetID: s.TargetID, ownerID: s.OwnerID, resolvedBy: s.ResolvedBy,
		targetType: s.TargetType, reason: s.Reason, note: s.Note, resolution: s.Resolution, status: s.Status,
		createdAt: s.CreatedAt, resolvedAt: s.ResolvedAt}
	r.Restore(s.Version)
	return r
}

// Filter narrows ListReports.
type Filter struct {
	Status  Status
	OwnerID int64
	Limit   int
	Cursor  string
}

type Repository interface {
	NextID(ctx context.Context) (int64, error)
	Get(ctx context.Context, id int64) (*Report, error)
	// Save inserts or updates (optimistic) and writes events to the outbox.
	// A duplicate open report by the same reader on the same target conflicts.
	Save(ctx context.Context, r *Report) error
	OpenBy(ctx context.Context, reporterID int64) (int, error)
	List(ctx context.Context, f Filter) ([]*Report, string, error)
	// Owner resolves who wrote a post or comment (from projections); 0 if unknown.
	Owner(ctx context.Context, tt TargetType, targetID int64) (int64, error)
}
