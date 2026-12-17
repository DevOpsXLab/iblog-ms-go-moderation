// Command api serves ModerationService over gRPC plus health over HTTP.
package main

import (
	moderationv1 "github.com/iBlog/iblog-ms-go-moderation/gen/iblog/moderation/v1"
	"github.com/iBlog/iblog-ms-go-moderation/internal/app"
	"github.com/iBlog/iblog-ms-go-moderation/internal/app/runx"
	"github.com/iBlog/iblog-ms-go-moderation/internal/infrastructure/accessrules"
	"github.com/iBlog/iblog-ms-go-moderation/internal/interfaces/grpcapi"
	"github.com/iBlog/iblog-ms-go-moderation/internal/interfaces/grpcx"
)

func main() {
	ctx, stop := runx.SignalContext()
	defer stop()
	a, err := app.New(ctx)
	if err != nil {
		runx.Fatal("moderation api", err)
	}
	defer a.Close()
	if err := a.Infra.RequireVerifier(); err != nil {
		runx.Fatal("moderation api", err)
	}
	rules := &accessrules.Store{Redis: a.Infra.Redis, Log: a.Infra.Log}
	go rules.Run(ctx)
	gs := grpcx.NewServer(grpcx.ServerOptions{Policies: rules.Policies, Verifier: a.Infra.Verifier, Log: a.Infra.Log})
	moderationv1.RegisterModerationServiceServer(gs, &grpcapi.Server{App: a.Svc})
	if err := runx.Serve(ctx, a.Infra.Log, a.Cfg.GRPCAddr, gs, a.Cfg.HTTPAddr, runx.Health(a.Infra.Pool, nil)); err != nil {
		runx.Fatal("moderation api", err)
	}
}
