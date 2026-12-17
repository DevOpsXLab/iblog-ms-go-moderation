package report

import (
	"testing"
	"time"

	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/shared/errs"
)

func TestReportRules(t *testing.T) {
	now := time.Now()
	if _, err := File(1, 5, Post, 9, 5, "spam", "", now); !errs.Is(err, "report.self") {
		t.Fatalf("self: %v", err)
	}
	if _, err := File(1, 5, Post, 9, 6, "other", " ", now); !errs.Is(err, "report.note_required") {
		t.Fatalf("other without note: %v", err)
	}
	if _, err := File(1, 5, Post, 9, 6, "nope", "", now); !errs.Is(err, "report.reason_invalid") {
		t.Fatalf("reason: %v", err)
	}
	r, err := File(1, 5, Comment, 9, 6, "hate", "", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Resolve(6, false, true, false, "", now); !errs.Is(err, "report.own_case") {
		t.Fatalf("own case: %v", err)
	}
	if err := r.Resolve(7, false, true, true, "removed", now); err != nil || r.Status() != Actioned {
		t.Fatalf("resolve: %v", err)
	}
	if err := r.Resolve(7, false, false, false, "", now); !errs.Is(err, "report.closed") {
		t.Fatalf("twice: %v", err)
	}
}

func TestAdminResolvesOwnCase(t *testing.T) {
	r, _ := File(1, 5, Post, 9, 6, "spam", "", time.Now())
	if err := r.Resolve(6, true, true, false, "", time.Now()); err != nil {
		t.Fatalf("admin on own case: %v", err)
	}
}
