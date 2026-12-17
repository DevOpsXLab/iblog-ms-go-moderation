// Package grpcapi exposes the moderation context as ModerationService.
package grpcapi

import (
	"cmp"
	"context"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	moderationv1 "github.com/iBlog/iblog-ms-go-moderation/gen/iblog/moderation/v1"
	"github.com/iBlog/iblog-ms-go-moderation/internal/application"
	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/report"
	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/sanction"
	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/shared/errs"
	"github.com/iBlog/iblog-ms-go-moderation/internal/infrastructure/postgres"
	"github.com/iBlog/iblog-ms-go-moderation/internal/interfaces/grpcx"
)

type Server struct {
	moderationv1.UnimplementedModerationServiceServer
	App *application.Service
}

// staff returns the caller when their token grants perm. Admin (lifting or
// setting permanent bans) is a wildcard role.
func staff(ctx context.Context, perm string) (sanction.Actor, error) {
	c, err := grpcx.RequireUser(ctx)
	if err != nil {
		return sanction.Actor{}, err
	}
	resource, action, _ := strings.Cut(perm, ".")
	if ok, err := grpcx.Authorize(ctx, c, resource, action, 0); err != nil {
		return sanction.Actor{}, err
	} else if !ok {
		return sanction.Actor{}, errs.Forbidden("moderation.staff_only", "missing permission %s", perm)
	}
	return sanction.Actor{ID: c.UserID, Admin: c.Can("*")}, nil
}

var statuses = map[report.Status]moderationv1.ReportStatus{
	report.Open: moderationv1.ReportStatus_REPORT_STATUS_OPEN, report.Actioned: moderationv1.ReportStatus_REPORT_STATUS_ACTIONED,
	report.Dismissed: moderationv1.ReportStatus_REPORT_STATUS_DISMISSED,
}

func ts(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func reportProto(r *report.Report) *moderationv1.Report {
	ca := r.CreatedAt()
	return &moderationv1.Report{
		Id: r.ID(), ReporterId: r.ReporterID(), TargetType: postgres.TargetProto(r.TargetType()), TargetId: r.TargetID(),
		TargetOwnerId: r.OwnerID(), Reason: r.Reason(), Note: r.Note(), Status: statuses[r.Status()],
		Resolution: r.Resolution(), ResolvedBy: r.ResolvedBy(), CreatedAt: ts(&ca), ResolvedAt: ts(r.ResolvedAt()),
	}
}

func sanctionProto(s *sanction.Sanction) *moderationv1.Sanction {
	if s == nil {
		return nil
	}
	ca := s.CreatedAt()
	return &moderationv1.Sanction{UserId: s.UserID(), Reason: s.Reason(), Until: ts(s.Until()), ActorId: s.ActorID(), CreatedAt: ts(&ca)}
}

func (s *Server) FileReport(ctx context.Context, r *moderationv1.FileReportRequest) (*moderationv1.FileReportResponse, error) {
	c, err := grpcx.RequireUser(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := grpcx.Authorize(ctx, c, "report", "create", 0); err != nil {
		return nil, err
	}
	x, err := s.App.FileReport(ctx, c.UserID, postgres.TargetFromProto(r.GetTargetType()), r.GetTargetId(), r.GetReason(), r.GetNote())
	if err != nil {
		return nil, err
	}
	return &moderationv1.FileReportResponse{Report: reportProto(x)}, nil
}

func (s *Server) ListReports(ctx context.Context, r *moderationv1.ListReportsRequest) (*moderationv1.ListReportsResponse, error) {
	if _, err := staff(ctx, "report.moderate"); err != nil {
		return nil, err
	}
	var st report.Status
	for d, p := range statuses {
		if p == r.GetStatus() {
			st = d
		}
	}
	items, next, err := s.App.ListReports(ctx, report.Filter{Status: st, OwnerID: r.GetTargetOwnerId(), Limit: int(r.GetLimit()), Cursor: r.GetCursor()})
	if err != nil {
		return nil, err
	}
	out := make([]*moderationv1.Report, len(items))
	for i, x := range items {
		out[i] = reportProto(x)
	}
	return &moderationv1.ListReportsResponse{Reports: out, NextCursor: next}, nil
}

func (s *Server) ResolveReport(ctx context.Context, r *moderationv1.ResolveReportRequest) (*moderationv1.ResolveReportResponse, error) {
	a, err := staff(ctx, "report.moderate")
	if err != nil {
		return nil, err
	}
	x, err := s.App.ResolveReport(ctx, a, r.GetReportId(), r.GetActioned(), r.GetRemove(), r.GetResolution())
	if err != nil {
		return nil, err
	}
	return &moderationv1.ResolveReportResponse{Report: reportProto(x)}, nil
}

func (s *Server) SanctionUser(ctx context.Context, r *moderationv1.SanctionUserRequest) (*moderationv1.SanctionUserResponse, error) {
	a, err := staff(ctx, "user.ban")
	if err != nil {
		return nil, err
	}
	x, err := s.App.Sanction(ctx, a, r.GetUserId(), r.GetReason(), int(r.GetDays()))
	if err != nil {
		return nil, err
	}
	return &moderationv1.SanctionUserResponse{Sanction: sanctionProto(x)}, nil
}

func (s *Server) LiftSanction(ctx context.Context, r *moderationv1.LiftSanctionRequest) (*moderationv1.LiftSanctionResponse, error) {
	a, err := staff(ctx, "user.ban")
	if err != nil {
		return nil, err
	}
	return &moderationv1.LiftSanctionResponse{}, s.App.Lift(ctx, a, r.GetUserId())
}

func (s *Server) GetSanction(ctx context.Context, r *moderationv1.GetSanctionRequest) (*moderationv1.GetSanctionResponse, error) {
	if _, err := staff(ctx, "user.ban"); err != nil {
		return nil, err
	}
	x, err := s.App.Current(ctx, r.GetUserId())
	if err != nil {
		return nil, err
	}
	return &moderationv1.GetSanctionResponse{Sanction: sanctionProto(x)}, nil
}

func (s *Server) GetMySanction(ctx context.Context, _ *moderationv1.GetMySanctionRequest) (*moderationv1.GetMySanctionResponse, error) {
	c, err := grpcx.RequireUser(ctx)
	if err != nil {
		return nil, err
	}
	x, err := s.App.Current(ctx, c.UserID)
	if err != nil {
		return nil, err
	}
	return &moderationv1.GetMySanctionResponse{Sanction: sanctionProto(x)}, nil
}

func (s *Server) ListSanctions(ctx context.Context, r *moderationv1.ListSanctionsRequest) (*moderationv1.ListSanctionsResponse, error) {
	if _, err := staff(ctx, "user.ban"); err != nil {
		return nil, err
	}
	var after int64
	if c := r.GetCursor(); c != "" {
		var err error
		if after, err = strconv.ParseInt(c, 10, 64); err != nil {
			return nil, errs.Invalid("sanction.cursor_invalid", "cursor is not valid")
		}
	}
	limit := min(max(cmp.Or(int(r.GetLimit()), 20), 1), 100)
	xs, err := s.App.ActiveSanctions(ctx, after, limit)
	if err != nil {
		return nil, err
	}
	out := &moderationv1.ListSanctionsResponse{Sanctions: make([]*moderationv1.Sanction, len(xs))}
	for i, x := range xs {
		out.Sanctions[i] = sanctionProto(x)
	}
	if len(xs) == limit {
		out.NextCursor = strconv.FormatInt(xs[len(xs)-1].UserID(), 10)
	}
	return out, nil
}
