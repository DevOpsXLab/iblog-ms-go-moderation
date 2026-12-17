// Package app wires the moderation service.
package app

import (
	"context"

	"github.com/iBlog/iblog-ms-go-moderation/internal/app/boot"
	"github.com/iBlog/iblog-ms-go-moderation/internal/app/config"
	"github.com/iBlog/iblog-ms-go-moderation/internal/application"
	"github.com/iBlog/iblog-ms-go-moderation/internal/domain/shared/ddd"
	"github.com/iBlog/iblog-ms-go-moderation/internal/infrastructure/postgres"
)

type App struct {
	Cfg   config.Base
	Infra *boot.Infra
	Svc   *application.Service
}

func New(ctx context.Context) (*App, error) {
	cfg, err := config.Load[config.Base]()
	if err != nil {
		return nil, err
	}
	in, err := boot.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}
	reports := &postgres.Reports{Pool: in.Pool}
	svc := &application.Service{
		Reports:   reports,
		Sanctions: &postgres.Sanctions{Pool: in.Pool},
		Refs:      reports,
		Purges:    reports,
		Clock:     ddd.SystemClock{},
	}
	return &App{Cfg: cfg, Infra: in, Svc: svc}, nil
}

func (a *App) Close() { a.Infra.Close() }
