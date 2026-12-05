package storage

import (
	"context"
	"errors"
	"testing"
)

func TestConnectorStores(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	userID := testUser(t, ctx, "connectors-store@test.dev")
	other := testUser(t, ctx, "connectors-other@test.dev")
	for _, q := range []string{
		`DELETE FROM connector_items WHERE user_id = $1`,
		`DELETE FROM connector_digests WHERE user_id = $1`,
		`DELETE FROM slack_links WHERE user_id = $1`,
		`DELETE FROM connector_threads WHERE user_id = $1`,
	} {
		if _, err := pool.Exec(ctx, q, userID); err != nil {
			t.Fatalf("cleanup: %v", err)
		}
	}

	items := NewConnectorItems(pool)
	if _, err := items.Get(ctx, userID, "google_drive", "f1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing item: %v", err)
	}
	if err := items.Upsert(ctx, ConnectorItem{UserID: userID, Provider: "google_drive", ExternalID: "f1", Version: "v1", Title: "Plan"}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := items.Upsert(ctx, ConnectorItem{UserID: userID, Provider: "google_drive", ExternalID: "f1", Version: "v2", Title: "Plan"}); err != nil {
		t.Fatalf("re-upsert: %v", err)
	}
	got, err := items.Get(ctx, userID, "google_drive", "f1")
	if err != nil || got.Version != "v2" {
		t.Fatalf("item: %+v %v", got, err)
	}

	bots := NewBots(pool)
	bot, err := bots.Create(ctx, Bot{UserID: userID, Name: "Digest"})
	if err != nil {
		t.Fatalf("bot: %v", err)
	}
	digests := NewConnectorDigests(pool)
	if _, err := digests.Get(ctx, userID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing digest: %v", err)
	}
	d, err := digests.Upsert(ctx, ConnectorDigest{UserID: userID, BotID: bot.ID, Sources: []string{"gmail", "notion"}, WindowHours: 12, SlackChannel: "C1"})
	if err != nil || len(d.Sources) != 2 || d.WindowHours != 12 || d.SlackChannel != "C1" {
		t.Fatalf("digest: %+v %v", d, err)
	}
	if by, err := digests.ByBot(ctx, bot.ID); err != nil || by.UserID != userID {
		t.Fatalf("by bot: %+v %v", by, err)
	}
	if err := digests.Delete(ctx, userID); err != nil {
		t.Fatalf("delete digest: %v", err)
	}

	links := NewSlackLinks(pool)
	if err := links.Upsert(ctx, SlackLink{UserID: other, TeamID: "T1", SlackUserID: "U1"}); err != nil {
		t.Fatalf("link other: %v", err)
	}
	if err := links.Upsert(ctx, SlackLink{UserID: userID, TeamID: "T1", SlackUserID: "U1", BotUserID: "B1"}); err != nil {
		t.Fatalf("link: %v", err)
	}
	if _, err := links.ByUser(ctx, other); !errors.Is(err, ErrNotFound) {
		t.Fatalf("identity must move to the newest account: %v", err)
	}
	link, err := links.ByIdentity(ctx, "T1", "U1")
	if err != nil || link.UserID != userID || link.BotUserID != "B1" {
		t.Fatalf("identity: %+v %v", link, err)
	}
	if err := links.SetBot(ctx, userID, bot.ID); err != nil {
		t.Fatalf("set bot: %v", err)
	}

	conv, err := NewConversations(pool).Create(ctx, userID, "Slack", ConversationPatch{})
	if err != nil {
		t.Fatalf("conversation: %v", err)
	}
	threads := NewConnectorThreads(pool)
	if err := threads.Create(ctx, ConnectorThread{ConversationID: conv.ID, UserID: userID, TeamID: "T1", ChannelID: "D1", ThreadTS: ""}); err != nil {
		t.Fatalf("thread: %v", err)
	}
	found, err := threads.Find(ctx, "T1", "D1", "")
	if err != nil || found.ConversationID != conv.ID {
		t.Fatalf("find: %+v %v", found, err)
	}
	if by, err := threads.ByConversation(ctx, conv.ID); err != nil || by.ChannelID != "D1" {
		t.Fatalf("by conversation: %+v %v", by, err)
	}
	if err := links.Delete(ctx, userID); err != nil {
		t.Fatalf("delete link: %v", err)
	}
}
