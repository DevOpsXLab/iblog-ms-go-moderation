// Package consumers feeds Kafka messages to the moderation context.
package consumers

import (
	"context"
	"fmt"

	"github.com/twmb/franz-go/pkg/kgo"

	contentv1 "github.com/iBlog/iblog-ms-go-moderation/gen/iblog/content/v1"
	engagementv1 "github.com/iBlog/iblog-ms-go-moderation/gen/iblog/engagement/v1"
	"github.com/iBlog/iblog-ms-go-moderation/internal/application"
	"github.com/iBlog/iblog-ms-go-moderation/internal/infrastructure/kafkax"
	"github.com/iBlog/iblog-ms-go-moderation/internal/infrastructure/purgeack"
	"github.com/iBlog/iblog-ms-go-moderation/internal/infrastructure/topics"
)

var Topics = []string{topics.ContentPost, topics.Engagement, topics.AccountPurge}

type Handlers struct{ App *application.Service }

// Handle is idempotent: authorship rows are upserts and the purge rewrites
// nothing the second time.
func (h Handlers) Handle(ctx context.Context, rec *kgo.Record) error {
	switch kafkax.BaseTopic(rec.Topic) {
	case topics.ContentPost:
		var m contentv1.PostEvent
		if err := kafkax.Decode(rec, &m); err != nil {
			return err
		}
		if e := m.GetCreated(); e != nil {
			return h.App.PostWritten(ctx, e.GetPostId(), e.GetAuthorId())
		}
		if e := m.GetPublished(); e != nil {
			return h.App.PostWritten(ctx, e.GetPostId(), e.GetAuthorId())
		}
	case topics.Engagement:
		var m engagementv1.EngagementEvent
		if err := kafkax.Decode(rec, &m); err != nil {
			return err
		}
		if e := m.GetCommentAdded(); e != nil {
			return h.App.CommentWritten(ctx, e.GetCommentId(), e.GetAuthorId())
		}
	case topics.AccountPurge:
		userID, ok, err := purgeack.Requested(rec, "moderation")
		if err != nil || !ok {
			return err
		}
		return h.App.PurgeUser(ctx, userID)
	default:
		return kafkax.Permanent(fmt.Errorf("moderation: unexpected topic %s", rec.Topic))
	}
	return nil
}
