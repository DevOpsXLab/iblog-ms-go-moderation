// Package sanction is the Sanction aggregate: a user's suspension or ban.
package sanction

import (
	"context"
	"strings"
	"time"

	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/shared/ddd"
	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/shared/errs"
)

// MaxSuspensionDays is the longest suspension a moderator may give; a
// permanent ban needs an admin.
const MaxSuspensionDays = 365

type Imposed struct {
	UserID, ActorID int64
	Reason          string
	Until           *time.Time
}

func (Imposed) EventName() string { return "moderation.user.sanctioned" }

type Lifted struct{ UserID int64 }

func (Lifted) EventName() string { return "moderation.sanction.lifted" }

// Actor is who acts, with the authority their role gives.
type Actor struct {
	ID    int64
	Admin bool
}

type Sanction struct {
	ddd.AggregateRoot
	userID, actorID int64
	reason          string
	until           *time.Time
	createdAt       time.Time
	active          bool
}

// None is a user in good standing.
func None(userID int64) *Sanction { return &Sanction{userID: userID} }

// Impose suspends for days, or bans when days == 0 (admin only). A new
// sanction replaces the current one.
func (s *Sanction) Impose(by Actor, reason string, days int, now time.Time) error {
	if by.ID == s.userID {
		return errs.Forbidden("sanction.self", "you cannot sanction yourself")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return errs.Invalid("sanction.reason_required", "reason is required")
	}
	if days < 0 || days > MaxSuspensionDays {
		return errs.Invalid("sanction.days_invalid", "days must be 0 (ban) to 365")
	}
	var until *time.Time
	if days == 0 {
		if !by.Admin {
			return errs.Forbidden("sanction.ban_admin_only", "only an admin can ban permanently")
		}
	} else {
		u := now.Add(time.Duration(days) * 24 * time.Hour)
		until = &u
	}
	// A moderator cannot shorten an admin's ban by replacing it.
	if s.Active(now) && s.until == nil && !by.Admin {
		return errs.Forbidden("sanction.banned", "user is banned; only an admin can change it")
	}
	s.actorID, s.reason, s.until, s.createdAt, s.active = by.ID, reason, until, now, true
	s.Record(Imposed{UserID: s.userID, ActorID: by.ID, Reason: reason, Until: until})
	return nil
}

// Lift ends the sanction early (or on expiry, with by.Admin true for the system).
func (s *Sanction) Lift(by Actor, now time.Time) error {
	if !s.active {
		return errs.NotFound("sanction.none", "user has no active sanction")
	}
	if s.until == nil && !by.Admin {
		return errs.Forbidden("sanction.ban_admin_only", "only an admin can lift a ban")
	}
	s.active = false
	s.Record(Lifted{UserID: s.userID})
	return nil
}

// Active reports whether the sanction still applies at now.
func (s *Sanction) Active(now time.Time) bool {
	return s.active && (s.until == nil || now.Before(*s.until))
}

// Expired: active in storage but past its end, waiting for the sweeper.
func (s *Sanction) Expired(now time.Time) bool {
	return s.active && s.until != nil && !now.Before(*s.until)
}

func (s *Sanction) UserID() int64        { return s.userID }
func (s *Sanction) ActorID() int64       { return s.actorID }
func (s *Sanction) Reason() string       { return s.reason }
func (s *Sanction) Until() *time.Time    { return s.until }
func (s *Sanction) CreatedAt() time.Time { return s.createdAt }

// InForce is the stored flag: set by Impose, cleared by Lift (expiry included).
func (s *Sanction) InForce() bool { return s.active }

type Snapshot struct {
	UserID, ActorID, Version int64
	Reason                   string
	Until                    *time.Time
	CreatedAt                time.Time
	Active                   bool
}

func Rehydrate(x Snapshot) *Sanction {
	s := &Sanction{userID: x.UserID, actorID: x.ActorID, reason: x.Reason, until: x.Until, createdAt: x.CreatedAt, active: x.Active}
	s.Restore(x.Version)
	return s
}

type Repository interface {
	Get(ctx context.Context, userID int64) (*Sanction, error)
	Save(ctx context.Context, s *Sanction) error
	// Expired lists users whose timed sanction has run out.
	Expired(ctx context.Context, now time.Time, limit int) ([]int64, error)
	// Active pages sanctions in force at now, by user id.
	Active(ctx context.Context, now time.Time, after int64, limit int) ([]*Sanction, error)
}
