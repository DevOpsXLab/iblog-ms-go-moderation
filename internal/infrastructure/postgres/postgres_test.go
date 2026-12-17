package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/iBlog/iblog-ms-go-moderation/internal/application"
	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/report"
	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/sanction"
	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/shared/errs"
	"github.com/iBlog/iblog-ms-go-moderation/internal/testkit"
	"github.com/iBlog/iblog-ms-go-moderation/migrations"
)

type clock struct{ t time.Time }

func (c *clock) Now() time.Time { return c.t }

func TestModerationFlow(t *testing.T) {
	pool := testkit.Postgres(t, migrations.FS)
	ctx := context.Background()
	reports := &Reports{Pool: pool}
	clk := &clock{t: time.Now().UTC().Truncate(time.Microsecond)}
	svc := &application.Service{Reports: reports, Sanctions: &Sanctions{Pool: pool}, Refs: reports, Purges: reports, Clock: clk}

	if _, err := svc.FileReport(ctx, 1, report.Post, 50, "spam", ""); !errs.Is(err, "report.target_not_found") {
		t.Fatalf("unknown post: %v", err)
	}
	_ = svc.PostWritten(ctx, 50, 9)
	r, err := svc.FileReport(ctx, 1, report.Post, 50, "spam", "")
	if err != nil || r.OwnerID() != 9 {
		t.Fatalf("file: %v", err)
	}
	if _, err := svc.FileReport(ctx, 1, report.Post, 50, "spam", ""); !errs.Is(err, "report.duplicate") {
		t.Fatalf("duplicate: %v", err)
	}
	if _, err := svc.FileReport(ctx, 2, report.User, 9, "harassment", ""); err != nil {
		t.Fatal(err)
	}

	open, next, err := svc.ListReports(ctx, report.Filter{Status: report.Open, Limit: 1})
	if err != nil || len(open) != 1 || next == "" {
		t.Fatalf("page 1: %d %q %v", len(open), next, err)
	}
	rest, _, _ := svc.ListReports(ctx, report.Filter{Status: report.Open, Limit: 1, Cursor: next})
	if len(rest) != 1 || rest[0].ID() == open[0].ID() {
		t.Fatal("page 2 wrong")
	}

	_, _ = svc.FileReport(ctx, 3, report.Post, 50, "hate", "") // same post, second reporter
	if _, err := svc.ResolveReport(ctx, sanction.Actor{ID: 7}, r.ID(), false, true, ""); !errs.Is(err, "report.remove_invalid") {
		t.Fatalf("remove without action: %v", err)
	}
	if _, err := svc.ResolveReport(ctx, sanction.Actor{ID: 7}, r.ID(), true, true, "removed"); err != nil {
		t.Fatal(err)
	}
	if c := testkit.Count(t, pool, `SELECT count(*) FROM reports WHERE target_id = 50 AND status = 'open'`); c != 0 {
		t.Fatalf("sibling reports still open: %d", c)
	}

	// Suspension, then expiry by the sweeper emits SanctionLifted.
	mod := sanction.Actor{ID: 7}
	if _, err := svc.Sanction(ctx, mod, 9, "spam", 3); err != nil {
		t.Fatal(err)
	}
	if x, _ := svc.Current(ctx, 9); x == nil {
		t.Fatal("not sanctioned")
	}
	if xs, _ := svc.ActiveSanctions(ctx, 0, 10); len(xs) != 1 || xs[0].UserID() != 9 {
		t.Fatalf("active = %d", len(xs))
	}
	clk.t = clk.t.Add(4 * 24 * time.Hour)
	if err := svc.ExpireSanctions(ctx); err != nil {
		t.Fatal(err)
	}
	if x, _ := svc.Current(ctx, 9); x != nil {
		t.Fatal("still sanctioned after expiry")
	}
	if xs, _ := svc.ActiveSanctions(ctx, 0, 10); len(xs) != 0 {
		t.Fatal("expired still listed")
	}
	if c := testkit.Count(t, pool, `SELECT count(*) FROM sanctions WHERE active`); c != 0 {
		t.Fatalf("active rows = %d", c)
	}
	// events: 3 filed, 1 resolved, 1 sanctioned, 1 lifted.
	if c := testkit.Count(t, pool, `SELECT count(*) FROM outbox WHERE topic='moderation.v1'`); c != 6 {
		t.Fatalf("events = %d", c)
	}

	// Purge reporter 1: report kept, reporter forgotten.
	if err := svc.PurgeUser(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if c := testkit.Count(t, pool, `SELECT count(*) FROM reports WHERE reporter_id=1`); c != 0 {
		t.Fatal("reporter kept")
	}
	if c := testkit.Count(t, pool, `SELECT count(*) FROM reports`); c != 3 {
		t.Fatal("report lost")
	}
}
