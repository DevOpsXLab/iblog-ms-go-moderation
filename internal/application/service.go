// Package application holds the moderation context's use cases.
package application

import (
	"cmp"
	"context"
	"time"

	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/report"
	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/sanction"
	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/shared/ddd"
	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/shared/errs"
)

// Purger removes a user's moderation footprint and acks the purge saga.
type Purger interface {
	PurgeUser(ctx context.Context, userID int64) error
}

// Projections keep who wrote which post and comment.
type Projections interface {
	UpsertPost(ctx context.Context, postID, authorID int64) error
	UpsertComment(ctx context.Context, commentID, authorID int64) error
}

type Service struct {
	Reports   report.Repository
	Sanctions sanction.Repository
	Refs      Projections
	Purges    Purger
	Clock     ddd.Clock
}

// FileReport lets a reader flag a post, comment or user.
func (s *Service) FileReport(ctx context.Context, reporterID int64, tt report.TargetType, targetID int64, reason, note string) (*report.Report, error) {
	owner := targetID
	if tt != report.User {
		var err error
		if owner, err = s.Reports.Owner(ctx, tt, targetID); err != nil {
			return nil, err
		}
		if owner == 0 {
			return nil, errs.NotFound("report.target_not_found", "nothing to report there")
		}
	}
	n, err := s.Reports.OpenBy(ctx, reporterID)
	if err != nil {
		return nil, err
	}
	if n >= report.MaxOpenPerReporter {
		return nil, errs.Conflict("report.too_many_open", "you have too many open reports; wait for them to be reviewed")
	}
	id, err := s.Reports.NextID(ctx)
	if err != nil {
		return nil, err
	}
	r, err := report.File(id, reporterID, tt, targetID, owner, reason, note, s.Clock.Now())
	if err != nil {
		return nil, err
	}
	return r, s.Reports.Save(ctx, r)
}

func (s *Service) ListReports(ctx context.Context, f report.Filter) ([]*report.Report, string, error) {
	f.Limit = min(max(cmp.Or(f.Limit, 20), 1), 100)
	return s.Reports.List(ctx, f)
}

func (s *Service) ResolveReport(ctx context.Context, by sanction.Actor, id int64, actioned, remove bool, resolution string) (*report.Report, error) {
	r, err := s.Reports.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := r.Resolve(by.ID, by.Admin, actioned, remove, resolution, s.Clock.Now()); err != nil {
		return nil, err
	}
	return r, s.Reports.Save(ctx, r)
}

func (s *Service) Sanction(ctx context.Context, by sanction.Actor, userID int64, reason string, days int) (*sanction.Sanction, error) {
	if userID <= 0 {
		return nil, errs.Invalid("sanction.user_required", "user is required")
	}
	x, err := s.Sanctions.Get(ctx, userID)
	if err != nil {
		return nil, err
	}
	if err := x.Impose(by, reason, days, s.Clock.Now()); err != nil {
		return nil, err
	}
	return x, s.Sanctions.Save(ctx, x)
}

func (s *Service) Lift(ctx context.Context, by sanction.Actor, userID int64) error {
	x, err := s.Sanctions.Get(ctx, userID)
	if err != nil {
		return err
	}
	if err := x.Lift(by, s.Clock.Now()); err != nil {
		return err
	}
	return s.Sanctions.Save(ctx, x)
}

// Current returns the active sanction, or nil.
func (s *Service) Current(ctx context.Context, userID int64) (*sanction.Sanction, error) {
	x, err := s.Sanctions.Get(ctx, userID)
	if err != nil || !x.Active(s.Clock.Now()) {
		return nil, err
	}
	return x, nil
}

// ActiveSanctions is the moderators' list of users under a sanction.
func (s *Service) ActiveSanctions(ctx context.Context, after int64, limit int) ([]*sanction.Sanction, error) {
	return s.Sanctions.Active(ctx, s.Clock.Now(), after, min(max(cmp.Or(limit, 20), 1), 100))
}

// system lifts expired suspensions.
var system = sanction.Actor{ID: 0, Admin: true}

// ExpireSanctions lifts timed sanctions whose end has passed, emitting
// SanctionLifted for each. Run periodically by the worker.
func (s *Service) ExpireSanctions(ctx context.Context) error {
	now := s.Clock.Now()
	ids, err := s.Sanctions.Expired(ctx, now, 500)
	if err != nil {
		return err
	}
	for _, id := range ids {
		x, err := s.Sanctions.Get(ctx, id)
		if err != nil {
			return err
		}
		if !x.Expired(now) {
			continue // re-sanctioned meanwhile
		}
		if err := x.Lift(system, now); err != nil {
			return err
		}
		if err := s.Sanctions.Save(ctx, x); err != nil && !errs.Is(err, "moderation.concurrent_update") {
			return err
		}
	}
	return nil
}

func (s *Service) PostWritten(ctx context.Context, postID, authorID int64) error {
	return s.Refs.UpsertPost(ctx, postID, authorID)
}

func (s *Service) CommentWritten(ctx context.Context, commentID, authorID int64) error {
	return s.Refs.UpsertComment(ctx, commentID, authorID)
}

func (s *Service) PurgeUser(ctx context.Context, userID int64) error {
	return s.Purges.PurgeUser(ctx, userID)
}

// SweepEvery is how often the worker runs ExpireSanctions.
const SweepEvery = time.Minute
