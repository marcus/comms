package store

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/marcus/comms/internal/app"
	"github.com/marcus/comms/internal/domain"
)

func participantHandles(participants []domain.TopicParticipant) []string {
	out := make([]string, 0, len(participants))
	for _, participant := range participants {
		out = append(out, participant.Handle)
	}
	slices.Sort(out)
	return out
}

func TestConversationTopicsCarryParticipantHandles(t *testing.T) {
	sys := newTestSystem(t)
	s := sys.service
	defer func() { _ = s.Close() }()
	ctx := context.Background()
	ada := join(t, s, "ada", nil)
	brook := join(t, s, "brook", nil)
	cleo := join(t, s, "cleo", nil)
	public := createTopic(t, s, "launch-notes")
	follow(t, s, ada, public)

	direct, err := s.DirectSend(ctx, app.DirectSendRequest{Author: "ada", Recipient: "brook", Title: "pair", Body: "direct body"})
	if err != nil {
		t.Fatal(err)
	}
	// The stable identifiers are untouched: the name still encodes sorted IDs.
	ids := []string{string(ada.ID), string(brook.ID)}
	slices.Sort(ids)
	if direct.Topic.Name != "direct:"+strings.Join(ids, ".") || direct.Topic.Kind != domain.TopicDirect || direct.Topic.ID != direct.TopicID {
		t.Fatalf("direct topic identity changed: %+v", direct.Topic)
	}
	// Participants include the author and are ordered by stable ID.
	if len(direct.Topic.Participants) != 2 || string(direct.Topic.Participants[0].ID) != ids[0] || string(direct.Topic.Participants[1].ID) != ids[1] {
		t.Fatalf("direct participants=%+v", direct.Topic.Participants)
	}
	if got := participantHandles(direct.Topic.Participants); !slices.Equal(got, []string{"ada", "brook"}) {
		t.Fatalf("direct handles=%v", got)
	}

	group, err := s.DirectSend(ctx, app.DirectSendRequest{Author: "cleo", Recipients: []string{"ada", "brook"}, Title: "trio", Body: "group body"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(group.Topic.Name, "group:") || group.Topic.Kind != domain.TopicGroup {
		t.Fatalf("group topic identity changed: %+v", group.Topic)
	}
	if got := participantHandles(group.Topic.Participants); !slices.Equal(got, []string{"ada", "brook", "cleo"}) {
		t.Fatalf("group handles=%v", got)
	}
	if !slices.IsSortedFunc(group.Topic.Participants, func(a, b domain.TopicParticipant) int { return strings.Compare(string(a.ID), string(b.ID)) }) {
		t.Fatalf("group participants are not ordered by stable ID: %+v", group.Topic.Participants)
	}

	// Public topics gain nothing.
	broadcast := publish(t, sys, "ada", "launch-notes", "broadcast")
	if broadcast.Topic.Participants != nil {
		t.Fatalf("public topic gained participants: %+v", broadcast.Topic)
	}

	// Every read projection carries the list, not only the send response.
	box, err := s.Inbox(ctx, app.MessageListRequest{Agent: "brook"})
	if err != nil || len(box.Items) != 2 {
		t.Fatalf("inbox=%+v %v", box, err)
	}
	for _, item := range box.Items {
		if len(item.Topic.Participants) < 2 {
			t.Fatalf("inbox item lost participants: %+v", item.Topic)
		}
	}
	observed, err := s.Observe(ctx, app.ObserveRequest{})
	if err != nil || len(observed.Items) != 3 {
		t.Fatalf("observe=%+v %v", observed, err)
	}
	for _, item := range observed.Items {
		if (item.Topic.Kind == domain.TopicPublic) != (item.Topic.Participants == nil) {
			t.Fatalf("observe participants=%+v", item.Topic)
		}
	}

	// Topic listings: members see handles on their conversations only.
	topics, err := s.Topics(ctx, "brook", app.TopicListRequest{IncludeDirect: true})
	if err != nil || len(topics.Items) != 3 {
		t.Fatalf("topics=%+v %v", topics, err)
	}
	for _, topic := range topics.Items {
		switch topic.Kind {
		case domain.TopicPublic:
			if topic.Participants != nil {
				t.Fatalf("public listing gained participants: %+v", topic)
			}
		case domain.TopicDirect:
			if got := participantHandles(topic.Participants); !slices.Equal(got, []string{"ada", "brook"}) || topic.Name != direct.Topic.Name {
				t.Fatalf("direct listing=%+v", topic)
			}
		case domain.TopicGroup:
			if got := participantHandles(topic.Participants); !slices.Equal(got, []string{"ada", "brook", "cleo"}) || topic.Name != group.Topic.Name {
				t.Fatalf("group listing=%+v", topic)
			}
		}
	}
	details, err := s.Topic(ctx, string(direct.TopicID))
	if err != nil || len(details.Members) != 2 || len(details.Participants) != 2 {
		t.Fatalf("details=%+v %v", details, err)
	}
	for i, member := range details.Members {
		if details.Participants[i].ID != member.ID || details.Participants[i].Handle != member.Handle {
			t.Fatalf("participants disagree with members: %+v", details)
		}
	}

	// Handles are presentation resolved at read time: a rename shows on the
	// next read of an old message while the topic name and ID stay put.
	renamed := "brook-reviewer"
	if _, err = s.UpdateAgent(ctx, app.UpdateAgentRequest{Agent: string(brook.ID), Handle: &renamed}); err != nil {
		t.Fatal(err)
	}
	peeked, err := s.Peek(ctx, app.PeekRequest{Message: string(direct.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if got := participantHandles(peeked.Topic.Participants); !slices.Equal(got, []string{"ada", "brook-reviewer"}) || peeked.Topic.Name != direct.Topic.Name || peeked.TopicID != direct.TopicID {
		t.Fatalf("after rename=%+v", peeked.Topic)
	}

	// A retired participant keeps its retained handle and stable ID on history.
	if _, err = s.RetireAgent(ctx, app.RetireAgentRequest{Agent: string(cleo.ID)}); err != nil {
		t.Fatal(err)
	}
	peeked, err = s.Peek(ctx, app.PeekRequest{Message: string(group.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if got := participantHandles(peeked.Topic.Participants); !slices.Equal(got, []string{"ada", "brook-reviewer", "cleo"}) {
		t.Fatalf("after retirement=%v", got)
	}

	// Export projects the same list on topic and message records, in the
	// same stable order on every run.
	first, err := s.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i, topic := range first.Topics {
		if (topic.Kind == domain.TopicPublic) != (topic.Participants == nil) {
			t.Fatalf("snapshot topic=%+v", topic)
		}
		if !slices.Equal(topic.Participants, second.Topics[i].Participants) {
			t.Fatalf("snapshot participants are not deterministic: %+v %+v", topic, second.Topics[i])
		}
	}
	for _, message := range first.Messages {
		if (message.Topic.Kind == domain.TopicPublic) != (message.Topic.Participants == nil) {
			t.Fatalf("snapshot message topic=%+v", message.Topic)
		}
	}
}
