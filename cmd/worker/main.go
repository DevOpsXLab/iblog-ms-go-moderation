// Command worker runs the moderation outbox relay, its Kafka consumers and
// the sanction-expiry sweeper.
package main

import (
	"context"
	"errors"

	"golang.org/x/sync/errgroup"

	"github.com/iBlog/iblog-ms-go-moderation/internal/app"
	"github.com/iBlog/iblog-ms-go-moderation/internal/app/runx"
	"github.com/iBlog/iblog-ms-go-moderation/internal/application"
	"github.com/iBlog/iblog-ms-go-moderation/internal/infrastructure/kafkax"
	"github.com/iBlog/iblog-ms-go-moderation/internal/infrastructure/outbox"
	"github.com/iBlog/iblog-ms-go-moderation/internal/interfaces/consumers"
)

func main() {
	ctx, stop := runx.SignalContext()
	defer stop()
	a, err := app.New(ctx)
	if err != nil {
		runx.Fatal("moderation worker", err)
	}
	defer a.Close()
	producer, err := kafkax.NewProducer(a.Cfg.KafkaBrokers, "moderation-relay")
	if err != nil {
		runx.Fatal("moderation worker", err)
	}
	defer producer.Close()

	log := a.Infra.Log
	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error { return (&outbox.Relay{Pool: a.Infra.Pool, Producer: producer, Log: log}).Run(ctx) })
	g.Go(func() error {
		return (&kafkax.Consumer{Brokers: a.Cfg.KafkaBrokers, Group: "moderation", Topics: consumers.Topics,
			Handler: consumers.Handlers{App: a.Svc}.Handle, Log: log}).Run(ctx)
	})
	g.Go(func() error {
		return runx.Every(ctx, log, "expire sanctions", application.SweepEvery, a.Svc.ExpireSanctions)
	})
	if err := g.Wait(); err != nil && !errors.Is(err, context.Canceled) {
		runx.Fatal("moderation worker", err)
	}
}
