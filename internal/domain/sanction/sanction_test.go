package sanction

import (
	"testing"
	"time"

	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/shared/errs"
)

func TestSanctionRules(t *testing.T) {
	now := time.Now()
	mod, admin := Actor{ID: 2}, Actor{ID: 3, Admin: true}
	s := None(1)
	if err := s.Impose(Actor{ID: 1, Admin: true}, "x", 1, now); !errs.Is(err, "sanction.self") {
		t.Fatalf("self: %v", err)
	}
	if err := s.Impose(mod, "spam", 0, now); !errs.Is(err, "sanction.ban_admin_only") {
		t.Fatalf("mod ban: %v", err)
	}
	if err := s.Impose(mod, "spam", 7, now); err != nil || !s.Active(now) {
		t.Fatalf("suspend: %v", err)
	}
	if !s.Expired(now.Add(8 * 24 * time.Hour)) {
		t.Fatal("suspension should expire")
	}
	if err := s.Impose(admin, "abuse", 0, now); err != nil {
		t.Fatal(err)
	}
	if err := s.Impose(mod, "spam", 1, now); !errs.Is(err, "sanction.banned") {
		t.Fatalf("mod shortened ban: %v", err)
	}
	if err := s.Lift(mod, now); !errs.Is(err, "sanction.ban_admin_only") {
		t.Fatalf("mod lifted ban: %v", err)
	}
	if err := s.Lift(admin, now); err != nil || s.Active(now) {
		t.Fatalf("lift: %v", err)
	}
	if n := len(s.PullEvents()); n != 3 {
		t.Fatalf("events = %d", n)
	}
}
