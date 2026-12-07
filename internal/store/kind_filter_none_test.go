package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/marcus/comms/internal/app"
	"github.com/marcus/comms/internal/domain"
)

func TestKindFilterNoneMatchesUnlabelledMessages(t *testing.T) {
	sys := newTestSystem(t)
	ctx := context.Background()
	wren := join(t, sys.service, "wren", nil)
	juno := join(t, sys.service, "juno", nil)
	topic := createTopic(t, sys.service, "coord")
	follow(t, sys.service, wren, topic)
	follow(t, sys.service, juno, topic)
	var messages []domain.Message
	for _, kind := range []string{"", "ready", "status", "", "blocked", ""} {
		sys.clock.Advance(time.Second)
		m, err := sys.service.Publish(ctx, app.PublishRequest{Author: "juno", Topic: "coord", Title: "kind:" + kind, Body: "body", Kind: kind})
		if err != nil {
			t.Fatal(err)
		}
		messages = append(messages, m)
	}
	ids := func(indexes ...int) []domain.MessageID {
		out := make([]domain.MessageID, 0, len(indexes))
		for _, index := range indexes {
			out = append(out, messages[index].ID)
		}
		return out
	}
	inbox := func(req app.MessageListRequest) []domain.MessageID {
		t.Helper()
		var got []domain.MessageID
		for {
			page, err := sys.service.Inbox(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range page.Items {
				got = append(got, m.ID)
			}
			if page.NextCursor == "" {
				return got
			}
			req.Cursor = page.NextCursor
		}
	}
	// Inbox is newest first. Label-only filters keep skipping unlabelled
	// messages; the reserved label opts them in.
	for _, tc := range []struct {
		filter string
		want   []domain.MessageID
	}{
		{"", ids(5, 4, 3, 2, 1, 0)},
		{"ready,blocked", ids(4, 1)},
		{"_none", ids(5, 3, 0)},
		{"ready,blocked,_none", ids(5, 4, 3, 1, 0)},
		{"_none,status", ids(5, 3, 2, 0)},
	} {
		if got := inbox(app.MessageListRequest{Agent: "wren", Kind: tc.filter}); !slices.Equal(got, tc.want) {
			t.Errorf("inbox kind=%q got %v want %v", tc.filter, got, tc.want)
		}
		// Filtering happens before pagination.
		if got := inbox(app.MessageListRequest{Agent: "wren", Kind: tc.filter, PageRequest: app.PageRequest{Limit: 1}}); !slices.Equal(got, tc.want) {
			t.Errorf("paged inbox kind=%q got %v want %v", tc.filter, got, tc.want)
		}
	}
	// The filter combines with unread, self-inclusion and thread summaries.
	if _, err := sys.service.ReadThrough(ctx, app.ReadThroughRequest{Agent: "wren", Message: string(messages[2].ID)}); err != nil {
		t.Fatal(err)
	}
	if got := inbox(app.MessageListRequest{Agent: "wren", Kind: "ready,_none", UnreadOnly: true}); !slices.Equal(got, ids(5, 3)) {
		t.Errorf("unread got %v", got)
	}
	if got := inbox(app.MessageListRequest{Agent: "juno", Kind: "_none"}); len(got) != 0 {
		t.Errorf("own unlabelled messages leaked: %v", got)
	}
	if got := inbox(app.MessageListRequest{Agent: "juno", Kind: "_none", IncludeSelf: true}); !slices.Equal(got, ids(5, 3, 0)) {
		t.Errorf("include-self got %v", got)
	}
	sys.clock.Advance(time.Second)
	reply, err := sys.service.Reply(ctx, app.ReplyRequest{Author: "juno", Parent: string(messages[2].ID), Body: "unlabelled reply"})
	if err != nil {
		t.Fatal(err)
	}
	// The status root is filtered out, so its thread is summarized by the
	// unlabelled reply.
	threads := inbox(app.MessageListRequest{Agent: "wren", Kind: "_none", ThreadsOnly: true})
	slices.Sort(threads)
	want := append(ids(5, 3, 0), reply.ID)
	slices.Sort(want)
	if !slices.Equal(threads, want) {
		t.Errorf("threads got %v want %v", threads, want)
	}

	// Wait returns unread matches oldest first and echoes the filter.
	waitReq := app.MessageWaitRequest{Agent: "wren", Kind: "blocked,_none", From: "juno", Limit: 1, Timeout: time.Second}
	for _, want := range []domain.MessageID{messages[3].ID, messages[4].ID, messages[5].ID, reply.ID} {
		result, err := sys.service.WaitForMessages(ctx, waitReq)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Items) != 1 || result.Items[0].ID != want || result.Filter.Kind != "blocked,_none" {
			t.Fatalf("wait=%#v want %s", result, want)
		}
		waitReq.After = result.After
	}
	waitReq.Timeout = 10 * time.Millisecond
	if _, err := sys.service.WaitForMessages(ctx, waitReq); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("exhausted wait: %v", err)
	}

	// The reserved label never becomes a stored kind.
	for name, send := range map[string]func() error{
		"publish": func() error {
			_, err := sys.service.Publish(ctx, app.PublishRequest{Author: "juno", Topic: "coord", Title: "bad", Body: "body", Kind: domain.KindFilterNone})
			return err
		},
		"send": func() error {
			_, err := sys.service.DirectSend(ctx, app.DirectSendRequest{Author: "juno", Recipient: "wren", Title: "bad", Body: "body", Kind: domain.KindFilterNone})
			return err
		},
		"reply": func() error {
			_, err := sys.service.Reply(ctx, app.ReplyRequest{Author: "juno", Parent: string(messages[0].ID), Body: "body", Kind: domain.KindFilterNone})
			return err
		},
	} {
		if err := send(); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("%s stored the reserved kind: %v", name, err)
		}
	}
}

func TestWaitForKindNoneWakesOnUnlabelledArrival(t *testing.T) {
	sys := newTestSystem(t)
	ctx := context.Background()
	wren := join(t, sys.service, "wren", nil)
	juno := join(t, sys.service, "juno", nil)
	topic := createTopic(t, sys.service, "coord")
	follow(t, sys.service, wren, topic)
	follow(t, sys.service, juno, topic)
	result := make(chan app.MessageWaitResponse, 1)
	failure := make(chan error, 1)
	go func() {
		v, err := sys.service.WaitForMessages(ctx, app.MessageWaitRequest{Agent: "wren", Kind: "ready,_none", Timeout: 5 * time.Second})
		if err != nil {
			failure <- err
			return
		}
		result <- v
	}()
	if _, err := sys.service.Publish(ctx, app.PublishRequest{Author: "juno", Topic: "coord", Title: "progress", Body: "body", Kind: "status"}); err != nil {
		t.Fatal(err)
	}
	select {
	case v := <-result:
		t.Fatalf("chatter woke wait: %#v", v)
	case err := <-failure:
		t.Fatal(err)
	case <-time.After(20 * time.Millisecond):
	}
	plain, err := sys.service.Publish(ctx, app.PublishRequest{Author: "juno", Topic: "coord", Title: "review ready", Body: "sender set no kind"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case v := <-result:
		if len(v.Items) != 1 || v.Items[0].ID != plain.ID || v.Items[0].Kind != "" {
			t.Fatalf("wait=%#v", v)
		}
	case err := <-failure:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("unlabelled arrival did not wake wait")
	}
}

func TestReactionEventsKindFilterNone(t *testing.T) {
	sys := newTestSystem(t)
	defer func() { _ = sys.service.Close() }()
	ctx := context.Background()
	alice := join(t, sys.service, "alice", nil)
	join(t, sys.service, "bob", nil)
	plain := reactionMessage(t, sys, "", app.Expiry{})
	ready := reactionMessage(t, sys, "ready", app.Expiry{})
	for _, message := range []domain.Message{plain, ready} {
		if _, err := sys.service.React(ctx, app.ReactRequest{Message: string(message.ID), Agent: "bob", Reaction: "seen"}); err != nil {
			t.Fatal(err)
		}
	}
	for filter, want := range map[string][]domain.MessageID{
		"":            {plain.ID, ready.ID},
		"ready":       {ready.ID},
		"_none":       {plain.ID},
		"_none,ready": {plain.ID, ready.ID},
	} {
		events, err := sys.adapter.ReactionEvents(ctx, app.ReactionEventsRequest{AgentID: alice.ID, Kind: filter, Limit: 10}, sys.clock.Now())
		if err != nil {
			t.Fatal(err)
		}
		var got []domain.MessageID
		for _, event := range events.Items {
			got = append(got, event.MessageID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("kind=%q events=%v want %v", filter, got, want)
		}
	}
}
