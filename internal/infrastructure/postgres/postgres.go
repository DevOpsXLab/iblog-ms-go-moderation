// Package postgres stores reports, sanctions and authorship projections.
package postgres

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	moderationv1 "github.com/iBlog/iblog-ms-go-moderation/gen/iblog/moderation/v1"
	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/report"
	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/sanction"
	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/shared/ddd"
	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/shared/errs"
	"github.com/iBlog/iblog-ms-go-moderation/internal/infrastructure/msg"
	"github.com/iBlog/iblog-ms-go-moderation/internal/infrastructure/outbox"
	"github.com/iBlog/iblog-ms-go-moderation/internal/infrastructure/pgxx"
	"github.com/iBlog/iblog-ms-go-moderation/internal/infrastructure/purgeack"
	"github.com/iBlog/iblog-ms-go-moderation/internal/infrastructure/topics"
)

const service = "moderation"

var errConcurrent = errs.Conflict("moderation.concurrent_update", "changed meanwhile, try again")

// TargetProto maps the domain target type to the contract enum.
func TargetProto(t report.TargetType) moderationv1.TargetType {
	switch t {
	case report.Post:
		return moderationv1.TargetType_TARGET_TYPE_POST
	case report.Comment:
		return moderationv1.TargetType_TARGET_TYPE_COMMENT
	case report.User:
		return moderationv1.TargetType_TARGET_TYPE_USER
	}
	return moderationv1.TargetType_TARGET_TYPE_UNSPECIFIED
}

// TargetFromProto is the reverse ("" when unknown).
func TargetFromProto(t moderationv1.TargetType) report.TargetType {
	switch t {
	case moderationv1.TargetType_TARGET_TYPE_POST:
		return report.Post
	case moderationv1.TargetType_TARGET_TYPE_COMMENT:
		return report.Comment
	case moderationv1.TargetType_TARGET_TYPE_USER:
		return report.User
	}
	return ""
}

func event(ctx context.Context, keyUser int64, typ string, set func(*moderationv1.ModerationEvent)) outbox.Message {
	ev := &moderationv1.ModerationEvent{Meta: msg.EventMeta(ctx, service, typ, keyUser, 0)}
	set(ev)
	return outbox.Message{Topic: topics.Moderation, Key: strconv.FormatInt(keyUser, 10), Type: typ, Payload: ev, TraceParent: msg.TraceParent(ctx)}
}

func toOutbox(ctx context.Context, keyUser int64, events []ddd.Event) []outbox.Message {
	out := make([]outbox.Message, 0, len(events))
	for _, e := range events {
		var set func(*moderationv1.ModerationEvent)
		switch e := e.(type) {
		case report.Filed:
			set = func(v *moderationv1.ModerationEvent) {
				v.Event = &moderationv1.ModerationEvent_ReportFiled{ReportFiled: &moderationv1.ReportFiled{
					ReportId: e.ReportID, ReporterId: e.ReporterID, TargetType: TargetProto(e.TargetType), TargetId: e.TargetID, Reason: e.Reason}}
			}
		case report.Resolved:
			set = func(v *moderationv1.ModerationEvent) {
				v.Event = &moderationv1.ModerationEvent_ReportResolved{ReportResolved: &moderationv1.ReportResolved{
					ReportId: e.ReportID, ResolvedBy: e.ResolvedBy, Resolution: e.Resolution,
					TargetType: TargetProto(e.TargetType), TargetId: e.TargetID, TargetOwnerId: e.OwnerID, Remove: e.Remove}}
			}
		case sanction.Imposed:
			set = func(v *moderationv1.ModerationEvent) {
				x := &moderationv1.UserSanctioned{UserId: e.UserID, Reason: e.Reason, ActorId: e.ActorID}
				if e.Until != nil {
					x.Until = timestamppb.New(*e.Until)
				}
				v.Event = &moderationv1.ModerationEvent_UserSanctioned{UserSanctioned: x}
			}
		case sanction.Lifted:
			set = func(v *moderationv1.ModerationEvent) {
				v.Event = &moderationv1.ModerationEvent_SanctionLifted{SanctionLifted: &moderationv1.SanctionLifted{UserId: e.UserID}}
			}
		default:
			continue
		}
		out = append(out, event(ctx, keyUser, e.EventName(), set))
	}
	return out
}

// Reports implements report.Repository.
type Reports struct{ Pool *pgxpool.Pool }

var _ report.Repository = (*Reports)(nil)

func (r *Reports) NextID(ctx context.Context) (int64, error) {
	var id int64
	return id, r.Pool.QueryRow(ctx, `SELECT nextval('reports_id_seq')`).Scan(&id)
}

const reportCols = `id, reporter_id, target_type, target_id, owner_id, reason, note, status, resolution, resolved_by, created_at, resolved_at, version`

func scanReport(row pgx.Row) (*report.Report, error) {
	var s report.Snapshot
	var tt, st string
	err := row.Scan(&s.ID, &s.ReporterID, &tt, &s.TargetID, &s.OwnerID, &s.Reason, &s.Note, &st, &s.Resolution, &s.ResolvedBy, &s.CreatedAt, &s.ResolvedAt, &s.Version)
	if err != nil {
		return nil, err
	}
	s.TargetType, s.Status = report.TargetType(tt), report.Status(st)
	return report.Rehydrate(s), nil
}

func (r *Reports) Get(ctx context.Context, id int64) (*report.Report, error) {
	x, err := scanReport(r.Pool.QueryRow(ctx, `SELECT `+reportCols+` FROM reports WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errs.NotFound("report.not_found", "report not found")
	}
	return x, err
}

func (r *Reports) Save(ctx context.Context, x *report.Report) error {
	orig := x.OriginalVersion()
	events := x.PullEvents()
	return pgxx.WithTx(ctx, r.Pool, func(tx pgx.Tx) error {
		var err error
		var n int64
		if orig == 0 {
			_, err = tx.Exec(ctx, `INSERT INTO reports (`+reportCols+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
				x.ID(), x.ReporterID(), string(x.TargetType()), x.TargetID(), x.OwnerID(), x.Reason(), x.Note(), string(x.Status()),
				x.Resolution(), x.ResolvedBy(), x.CreatedAt(), x.ResolvedAt(), x.Version())
			if pgxx.IsUniqueViolation(err, "reports_open_once") {
				return errs.Conflict("report.duplicate", "you already reported this")
			}
			n = 1
		} else {
			var t interface{ RowsAffected() int64 }
			t, err = tx.Exec(ctx, `UPDATE reports SET reporter_id=$2, status=$3, resolution=$4, resolved_by=$5, resolved_at=$6, version=$7
				WHERE id=$1 AND version=$8`, x.ID(), x.ReporterID(), string(x.Status()), x.Resolution(), x.ResolvedBy(), x.ResolvedAt(), x.Version(), orig)
			if err == nil {
				n = t.RowsAffected()
			}
		}
		if err != nil {
			return err
		}
		if n == 0 {
			return errConcurrent
		}
		for _, e := range events {
			if _, ok := e.(report.Resolved); !ok {
				continue
			}
			// One decision settles every open report on the same target.
			if _, err := tx.Exec(ctx, `UPDATE reports SET status=$1, resolution=$2, resolved_by=$3, resolved_at=$4, version=version+1
				WHERE target_type=$5 AND target_id=$6 AND status='open' AND id<>$7`,
				string(x.Status()), fmt.Sprintf("closed with report #%d", x.ID()), x.ResolvedBy(), x.ResolvedAt(),
				string(x.TargetType()), x.TargetID(), x.ID()); err != nil {
				return err
			}
		}
		return outbox.Add(ctx, tx, toOutbox(ctx, x.OwnerID(), events)...)
	})
}

func (r *Reports) OpenBy(ctx context.Context, reporterID int64) (int, error) {
	var n int
	return n, r.Pool.QueryRow(ctx, `SELECT count(*) FROM reports WHERE reporter_id=$1 AND status='open'`, reporterID).Scan(&n)
}

// List pages oldest first (a queue); cursor is "<unix-nanos>.<id>".
func (r *Reports) List(ctx context.Context, f report.Filter) ([]*report.Report, string, error) {
	at, after := time.Unix(0, 0), int64(0)
	if f.Cursor != "" {
		b, err := base64.RawURLEncoding.DecodeString(f.Cursor)
		ns, id, ok := strings.Cut(string(b), ".")
		n, err1 := strconv.ParseInt(ns, 10, 64)
		i, err2 := strconv.ParseInt(id, 10, 64)
		if err != nil || !ok || err1 != nil || err2 != nil {
			return nil, "", errs.Invalid("report.cursor_invalid", "cursor is not valid")
		}
		at, after = time.Unix(0, n), i
	}
	rows, err := r.Pool.Query(ctx, `SELECT `+reportCols+` FROM reports
		WHERE (created_at, id) > ($1, $2) AND ($3 = '' OR status = $3) AND ($4 = 0 OR owner_id = $4)
		ORDER BY created_at, id LIMIT $5`, at, after, string(f.Status), f.OwnerID, f.Limit+1)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []*report.Report
	for rows.Next() {
		x, err := scanReport(rows)
		if err != nil {
			return nil, "", err
		}
		out = append(out, x)
	}
	if err := rows.Err(); err != nil || len(out) <= f.Limit {
		return out, "", err
	}
	out = out[:f.Limit]
	last := out[f.Limit-1]
	next := base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(last.CreatedAt().UnixNano(), 10) + "." + strconv.FormatInt(last.ID(), 10)))
	return out, next, nil
}

func (r *Reports) Owner(ctx context.Context, tt report.TargetType, id int64) (int64, error) {
	table := "post_refs"
	if tt == report.Comment {
		table = "comment_refs"
	}
	var owner int64
	err := r.Pool.QueryRow(ctx, `SELECT author_id FROM `+table+` WHERE id=$1`, id).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return owner, err
}

func (r *Reports) UpsertPost(ctx context.Context, id, authorID int64) error {
	_, err := r.Pool.Exec(ctx, `INSERT INTO post_refs (id, author_id) VALUES ($1,$2) ON CONFLICT (id) DO UPDATE SET author_id=EXCLUDED.author_id`, id, authorID)
	return err
}

func (r *Reports) UpsertComment(ctx context.Context, id, authorID int64) error {
	_, err := r.Pool.Exec(ctx, `INSERT INTO comment_refs (id, author_id) VALUES ($1,$2) ON CONFLICT (id) DO UPDATE SET author_id=EXCLUDED.author_id`, id, authorID)
	return err
}

// PurgeUser keeps reports and sanctions about the user's content as an audit
// trail, but forgets them as a reporter and drops authorship rows.
func (r *Reports) PurgeUser(ctx context.Context, userID int64) error {
	return pgxx.WithTx(ctx, r.Pool, func(tx pgx.Tx) error {
		for _, q := range []string{
			`UPDATE reports SET reporter_id=0, note='' WHERE reporter_id=$1`,
			`DELETE FROM post_refs WHERE author_id=$1`,
			`DELETE FROM comment_refs WHERE author_id=$1`,
			`DELETE FROM sanctions WHERE user_id=$1`,
		} {
			if _, err := tx.Exec(ctx, q, userID); err != nil {
				return err
			}
		}
		return outbox.Add(ctx, tx, purgeack.Ack(ctx, service, userID))
	})
}

// Sanctions implements sanction.Repository.
type Sanctions struct{ Pool *pgxpool.Pool }

var _ sanction.Repository = (*Sanctions)(nil)

func (s *Sanctions) Get(ctx context.Context, userID int64) (*sanction.Sanction, error) {
	var x sanction.Snapshot
	err := s.Pool.QueryRow(ctx, `SELECT user_id, actor_id, reason, until, active, created_at, version FROM sanctions WHERE user_id=$1`, userID).
		Scan(&x.UserID, &x.ActorID, &x.Reason, &x.Until, &x.Active, &x.CreatedAt, &x.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return sanction.None(userID), nil
	}
	if err != nil {
		return nil, err
	}
	return sanction.Rehydrate(x), nil
}

func (s *Sanctions) Save(ctx context.Context, x *sanction.Sanction) error {
	orig := x.OriginalVersion()
	events := x.PullEvents()
	if len(events) == 0 {
		return nil
	}
	return pgxx.WithTx(ctx, s.Pool, func(tx pgx.Tx) error {
		t, err := tx.Exec(ctx, `INSERT INTO sanctions (user_id, actor_id, reason, until, active, created_at, version)
			VALUES ($1,$2,$3,$4,$5,$6,$7)
			ON CONFLICT (user_id) DO UPDATE SET actor_id=EXCLUDED.actor_id, reason=EXCLUDED.reason, until=EXCLUDED.until,
				active=EXCLUDED.active, created_at=EXCLUDED.created_at, version=EXCLUDED.version
			WHERE sanctions.version=$8`,
			x.UserID(), x.ActorID(), x.Reason(), x.Until(), x.InForce(), x.CreatedAt(), x.Version(), orig)
		if err != nil {
			return err
		}
		if t.RowsAffected() == 0 {
			return errConcurrent
		}
		return outbox.Add(ctx, tx, toOutbox(ctx, x.UserID(), events)...)
	})
}

func (s *Sanctions) Expired(ctx context.Context, now time.Time, limit int) ([]int64, error) {
	rows, err := s.Pool.Query(ctx, `SELECT user_id FROM sanctions WHERE active AND until IS NOT NULL AND until <= $1 ORDER BY until LIMIT $2`, now, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func (s *Sanctions) Active(ctx context.Context, now time.Time, after int64, limit int) ([]*sanction.Sanction, error) {
	rows, err := s.Pool.Query(ctx, `SELECT user_id, actor_id, reason, until, active, created_at, version FROM sanctions
		WHERE active AND (until IS NULL OR until > $1) AND user_id > $2 ORDER BY user_id LIMIT $3`, now, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (*sanction.Sanction, error) {
		var x sanction.Snapshot
		err := row.Scan(&x.UserID, &x.ActorID, &x.Reason, &x.Until, &x.Active, &x.CreatedAt, &x.Version)
		return sanction.Rehydrate(x), err
	})
}
