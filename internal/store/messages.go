package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/marcus/comms/internal/app"
	"github.com/marcus/comms/internal/domain"
)

const messageCols = "id,topic_id,sequence,author_id,author_context_json,title,body,in_reply_to,thread_root_id,created_at,expires_at,metadata_json,kind"

func scanMessage(s interface{ Scan(...any) error }) (domain.Message, error) {
	var m domain.Message
	var authorJSON, recipientsJSON, reactionsJSON string
	var parent, metadata, participants sql.NullString
	var created int64
	var expires sql.NullInt64
	e := s.Scan(&m.ID, &m.TopicID, &m.Sequence, &m.AuthorID, &authorJSON, &m.Title, &m.Body, &parent, &m.ThreadRootID, &created, &expires, &metadata, &m.Kind, &m.AuthorHandle, &m.AuthorDisplayName, &m.Topic.Name, &m.Topic.Kind, &recipientsJSON, &reactionsJSON, &participants)
	if e != nil {
		return m, e
	}
	if m.Topic.Participants, e = decodeParticipants(participants); e != nil {
		return m, e
	}
	if e = json.Unmarshal([]byte(authorJSON), &m.AuthorContext); e != nil {
		return m, e
	}
	if parent.Valid {
		v := domain.MessageID(parent.String)
		m.InReplyTo = &v
	}
	if metadata.Valid {
		m.Metadata = json.RawMessage(metadata.String)
	}
	if e = json.Unmarshal([]byte(recipientsJSON), &m.RecipientIDs); e != nil {
		return m, e
	}
	var reactions []struct {
		Reaction  string         `json:"reaction"`
		AgentID   domain.AgentID `json:"agent_id"`
		CreatedAt int64          `json:"created_at"`
	}
	if e = json.Unmarshal([]byte(reactionsJSON), &reactions); e != nil {
		return m, e
	}
	m.Reactions = make([]domain.Reaction, 0, len(reactions))
	for _, reaction := range reactions {
		m.Reactions = append(m.Reactions, domain.Reaction{Reaction: reaction.Reaction, AgentID: reaction.AgentID, CreatedAt: timeFrom(reaction.CreatedAt)})
	}
	m.Topic.ID = m.TopicID
	m.CreatedAt = timeFrom(created)
	m.ExpiresAt = nullableTime(expires)
	return m, nil
}
func resolveMessage(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, ref string) (domain.Message, error) {
	m, e := scanMessage(q.QueryRowContext(ctx, "SELECT "+prefixedMessageCols("messages")+" FROM messages WHERE id=?", ref))
	if errors.Is(e, sql.ErrNoRows) {
		return m, fmt.Errorf("%w: message %q", app.ErrNotFound, ref)
	}
	return m, e
}

func (a *Adapter) Publish(ctx context.Context, p app.PreparedMessage) (_ domain.Message, storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	return withMutation(ctx, a, p.Mutation, "publish", p.Now, func(tx *sql.Tx) (domain.Message, error) {
		author, e := resolveAgent(ctx, tx, p.Author, p.Now)
		if e != nil {
			return domain.Message{}, e
		}
		topic, e := resolveTopic(ctx, tx, p.Topic)
		if e != nil {
			return domain.Message{}, e
		}
		if author.RetiredAt != nil || topic.ArchivedAt != nil {
			return domain.Message{}, fmt.Errorf("%w: author retired or topic archived", app.ErrConflict)
		}
		var active int
		if e = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM subscriptions WHERE agent_id=? AND topic_id=? AND unfollowed_at IS NULL)", author.ID, topic.ID).Scan(&active); e != nil {
			return domain.Message{}, e
		}
		if active == 0 {
			return domain.Message{}, fmt.Errorf("%w: author does not follow topic %q; run comms topic follow %s before publishing or replying", app.ErrConflict, topic.Name, topic.ID)
		}
		return insertMessage(ctx, tx, p, author, topic, nil)
	})
}

func (a *Adapter) DirectSend(ctx context.Context, p app.PreparedMessage) (_ domain.Message, storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	return withMutation(ctx, a, p.Mutation, "direct_send", p.Now, func(tx *sql.Tx) (domain.Message, error) {
		author, e := resolveAgent(ctx, tx, p.Author, p.Now)
		if e != nil {
			return domain.Message{}, e
		}
		refs := p.Recipients
		if len(refs) == 0 {
			refs = []string{p.Recipient}
		}
		ids := []domain.AgentID{author.ID}
		seen := map[domain.AgentID]bool{author.ID: true}
		if author.RetiredAt != nil {
			return domain.Message{}, fmt.Errorf("%w: direct participant is retired", app.ErrConflict)
		}
		for _, ref := range refs {
			recipient, err := resolveAgent(ctx, tx, ref, p.Now)
			if err != nil {
				return domain.Message{}, err
			}
			if seen[recipient.ID] {
				return domain.Message{}, fmt.Errorf("%w: recipient must be distinct from sender and other recipients", domain.ErrInvalid)
			}
			if recipient.RetiredAt != nil {
				return domain.Message{}, fmt.Errorf("%w: direct participant is retired", app.ErrConflict)
			}
			seen[recipient.ID] = true
			ids = append(ids, recipient.ID)
		}
		ref := domain.ConversationRef(ids)
		kind, base := domain.TopicDirect, "direct:"+ref.Key
		if len(ids) > 2 {
			kind = domain.TopicGroup
			base = fmt.Sprintf("group:%x", sha256.Sum256([]byte(ref.Key)))
		}

		var topicID string
		e = tx.QueryRowContext(ctx, "SELECT topic_id FROM topic_external_refs WHERE namespace=? AND external_key=?", ref.Namespace, ref.Key).Scan(&topicID)
		var topic domain.Topic
		switch {
		case errors.Is(e, sql.ErrNoRows):
			id, e := domain.NewTopicID()
			if e != nil {
				return domain.Message{}, e
			}
			name, e := uniqueTopicName(ctx, tx, base)
			if e != nil {
				return domain.Message{}, e
			}
			topic = domain.Topic{ID: id, Name: name, Kind: kind, NextSequence: 1, CreatedAt: p.Now, UpdatedAt: p.Now}
			if _, e = tx.ExecContext(ctx, "INSERT INTO topics("+topicInsertCols+") VALUES(?,?,?,?,?,1,?,?,NULL)", topic.ID, topic.Name, domain.TopicNameKey(topic.Name), topic.Kind, "", micros(p.Now), micros(p.Now)); e != nil {
				return domain.Message{}, e
			}
			if _, e = tx.ExecContext(ctx, "INSERT INTO topic_external_refs(namespace,external_key,topic_id) VALUES(?,?,?)", ref.Namespace, ref.Key, topic.ID); e != nil {
				return domain.Message{}, e
			}
			for _, id := range ids {
				if _, e = tx.ExecContext(ctx, "INSERT INTO subscriptions("+subscriptionCols+") VALUES(?,?,?,NULL,0,NULL,?)", id, topic.ID, micros(p.Now), micros(p.Now)); e != nil {
					return domain.Message{}, e
				}
			}
		case e != nil:
			return domain.Message{}, e
		default:
			topic, e = resolveTopic(ctx, tx, topicID)
			if e != nil {
				return domain.Message{}, e
			}
			if topic.ArchivedAt != nil || topic.Kind != kind {
				return domain.Message{}, fmt.Errorf("%w: direct topic is archived or inconsistent", app.ErrConflict)
			}
			rows, err := tx.QueryContext(ctx, "SELECT agent_id FROM subscriptions WHERE topic_id=? AND unfollowed_at IS NULL ORDER BY agent_id", topic.ID)
			if err != nil {
				return domain.Message{}, err
			}
			var members []domain.AgentID
			for rows.Next() {
				var id domain.AgentID
				if err = rows.Scan(&id); err != nil {
					_ = rows.Close()
					return domain.Message{}, err
				}
				members = append(members, id)
			}
			err = rows.Err()
			_ = rows.Close()
			if err != nil {
				return domain.Message{}, err
			}
			slices.Sort(ids)
			if !slices.Equal(members, ids) {
				return domain.Message{}, fmt.Errorf("%w: conversation membership is inconsistent", app.ErrConflict)
			}

		}
		return insertMessage(ctx, tx, p, author, topic, nil)
	})
}

func (a *Adapter) Reply(ctx context.Context, p app.PreparedMessage) (_ domain.Message, storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	return withMutation(ctx, a, p.Mutation, "reply", p.Now, func(tx *sql.Tx) (domain.Message, error) {
		author, e := resolveAgent(ctx, tx, p.Author, p.Now)
		if e != nil {
			return domain.Message{}, e
		}
		parent, e := resolveMessage(ctx, tx, p.Parent)
		if e != nil {
			return domain.Message{}, e
		}
		topic, e := resolveTopic(ctx, tx, string(parent.TopicID))
		if e != nil {
			return domain.Message{}, e
		}
		if author.RetiredAt != nil || topic.ArchivedAt != nil {
			return domain.Message{}, fmt.Errorf("%w: author retired or topic archived", app.ErrConflict)
		}
		var active int
		if e = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM subscriptions WHERE agent_id=? AND topic_id=? AND unfollowed_at IS NULL)", author.ID, topic.ID).Scan(&active); e != nil {
			return domain.Message{}, e
		}
		if active == 0 {
			return domain.Message{}, fmt.Errorf("%w: author does not follow topic %q; run comms topic follow %s before publishing or replying", app.ErrConflict, topic.Name, topic.ID)
		}
		return insertMessage(ctx, tx, p, author, topic, &parent)
	})
}

func insertMessage(ctx context.Context, tx *sql.Tx, p app.PreparedMessage, author domain.Agent, topic domain.Topic, parent *domain.Message) (domain.Message, error) {
	var sequence int64
	if e := tx.QueryRowContext(ctx, "UPDATE topics SET next_sequence=next_sequence+1,updated_at=? WHERE id=? RETURNING next_sequence-1", micros(p.Now), topic.ID).Scan(&sequence); e != nil {
		return domain.Message{}, e
	}
	ctxJSON, e := json.Marshal(domain.AuthorContext{Harness: author.Harness, Project: author.Project, SessionRef: author.SessionRef})
	if e != nil {
		return domain.Message{}, e
	}
	m := domain.Message{Topic: domain.MessageTopic{ID: topic.ID, Name: topic.Name, Kind: topic.Kind}, AuthorHandle: author.Handle, AuthorDisplayName: author.DisplayName, ID: p.ID, TopicID: topic.ID, Sequence: sequence, AuthorID: author.ID, AuthorContext: domain.AuthorContext{Harness: author.Harness, Project: author.Project, SessionRef: author.SessionRef}, Kind: p.Kind, Title: p.Title, Body: p.Body, ThreadRootID: p.ID, CreatedAt: p.Now, ExpiresAt: p.ExpiresAt, Metadata: p.Metadata}
	var parentID any
	if parent != nil {
		v := parent.ID
		m.InReplyTo = &v
		m.ThreadRootID = parent.ThreadRootID
		parentID = parent.ID
	}
	if e = m.Validate(parent != nil); e != nil {
		return domain.Message{}, e
	}
	// Persist the insertion high-water mark independently of retained messages:
	// expiry/purge must never cause a forward observer cursor to be reused.
	var ordinal int64
	if e = tx.QueryRowContext(ctx, "INSERT INTO store_meta(key,value) VALUES('message_ordinal',(SELECT COALESCE(MAX(rowid),0)+1 FROM messages)) ON CONFLICT(key) DO UPDATE SET value=MAX(CAST(value AS INTEGER),COALESCE((SELECT MAX(rowid) FROM messages),0))+1 RETURNING CAST(value AS INTEGER)").Scan(&ordinal); e != nil {
		return domain.Message{}, e
	}
	if _, e = tx.ExecContext(ctx, "INSERT INTO messages(rowid,"+messageCols+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)", ordinal, m.ID, m.TopicID, m.Sequence, m.AuthorID, string(ctxJSON), m.Title, m.Body, parentID, m.ThreadRootID, micros(m.CreatedAt), nullableMicros(m.ExpiresAt), rawJSON(m.Metadata), m.Kind); e != nil {
		return domain.Message{}, e
	}
	if _, e = tx.ExecContext(ctx, "INSERT INTO messages_fts(message_id,title,body) VALUES(?,?,?)", m.ID, m.Title, m.Body); e != nil {
		return domain.Message{}, e
	}
	return resolveMessage(ctx, tx, string(m.ID))
}

func pageMessages(ctx context.Context, db *sql.DB, query string, args []any, limit int, descending bool) (app.Page[domain.Message], error) {
	rows, e := db.QueryContext(ctx, query, args...)
	if e != nil {
		return app.Page[domain.Message]{}, e
	}
	defer func() { _ = rows.Close() }()
	out := app.Page[domain.Message]{Items: []domain.Message{}}
	for rows.Next() {
		m, e := scanMessage(rows)
		if e != nil {
			return out, e
		}
		out.Items = append(out.Items, m)
	}
	if e = rows.Err(); e != nil {
		return out, e
	}
	if len(out.Items) > limit {
		last := out.Items[limit-1]
		out.Items = out.Items[:limit]
		if descending {
			out.NextCursor = encodeCursor(strconv.FormatInt(micros(last.CreatedAt), 10), string(last.ID))
		} else {
			out.NextCursor = encodeCursor(strconv.FormatInt(last.Sequence, 10), string(last.ID))
		}
	}
	return out, nil
}

func pageMessagesLatestSequence(ctx context.Context, read *sql.DB, query string, args []any, limit int) (app.Page[domain.Message], error) {
	rows, e := read.QueryContext(ctx, query, args...)
	if e != nil {
		return app.Page[domain.Message]{}, e
	}
	defer func() { _ = rows.Close() }()
	out := app.Page[domain.Message]{Items: []domain.Message{}}
	for rows.Next() {
		m, e := scanMessage(rows)
		if e != nil {
			return out, e
		}
		out.Items = append(out.Items, m)
	}
	if e = rows.Err(); e != nil {
		return out, e
	}
	if len(out.Items) > limit {
		last := out.Items[limit-1]
		out.Items = out.Items[:limit]
		out.NextCursor = encodeCursor(strconv.FormatInt(last.Sequence, 10), string(last.ID))
	}
	// Reverse items in place so the returned window is rendered oldest-to-newest for readability.
	for i, j := 0, len(out.Items)-1; i < j; i, j = i+1, j-1 {
		out.Items[i], out.Items[j] = out.Items[j], out.Items[i]
	}
	return out, nil
}

// pairCursor decodes the shared opaque (position, id) continuation encoding.
// The position is a created_at stamp for time-ordered pages and a topic
// sequence for sequence-ordered pages; either way an empty cursor means start
// at the beginning and is reported as position 0.
func pairCursor(v string) (int64, string, error) {
	p, e := decodeCursor(v, 2)
	if e != nil {
		return 0, "", e
	}
	if p[0] == "" {
		return 0, "", nil
	}
	n, e := strconv.ParseInt(p[0], 10, 64)
	if e != nil {
		return 0, "", fmt.Errorf("%w: malformed cursor", domain.ErrInvalid)
	}
	return n, p[1], nil
}
func descendingCursor(v string) (int64, string, error) { return pairCursor(v) }
func ascendingCursor(v string) (int64, string, error)  { return pairCursor(v) }

// inboxVisible is the per-message inbox predicate: unexpired, optionally
// unread, and by default not written by the reader. It is applied inside the
// SQL statement, before LIMIT and cursor construction, so excluded messages
// never consume a page slot and pagination stays complete and stable.
func inboxVisible(alias string) string {
	return "(" + alias + ".expires_at IS NULL OR " + alias + ".expires_at>?) AND (?=0 OR " + alias + ".sequence>s.read_through_sequence) AND (?=1 OR " + alias + ".author_id<>?) AND " + kindPredicate(alias)
}

func inboxVisibleArgs(req app.MessageListRequest, agent domain.AgentID, now time.Time) []any {
	return []any{micros(now), req.UnreadOnly, req.IncludeSelf, agent, req.Kind, req.Kind}
}

func (a *Adapter) Inbox(ctx context.Context, req app.MessageListRequest, now time.Time) (_ app.Page[domain.Message], storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	ag, e := resolveAgent(ctx, a.read, req.Agent, now)
	if e != nil {
		return app.Page[domain.Message]{}, e
	}
	stamp, id, e := descendingCursor(req.Cursor)
	if e != nil {
		return app.Page[domain.Message]{}, e
	}
	// Thread summaries collapse to the earliest still-visible message of each
	// thread rather than to its structural root. When the reader started the
	// thread, its root is not visible to them and an incoming reply becomes
	// the summary, so replies in self-started threads never disappear.
	query := "SELECT " + prefixedMessageCols("m") +
		" FROM messages m JOIN subscriptions s ON s.topic_id=m.topic_id AND s.agent_id=? AND s.unfollowed_at IS NULL" +
		" WHERE " + inboxVisible("m") +
		" AND (?=0 OR m.sequence=(SELECT MIN(x.sequence) FROM messages x WHERE x.thread_root_id=m.thread_root_id AND " + inboxVisible("x") + "))" +
		" AND (?=0 OR m.created_at<? OR (m.created_at=? AND m.id<?))" +
		" ORDER BY m.created_at DESC,m.id DESC LIMIT ?"
	args := []any{ag.ID}
	args = append(args, inboxVisibleArgs(req, ag.ID, now)...)
	args = append(args, req.ThreadsOnly)
	args = append(args, inboxVisibleArgs(req, ag.ID, now)...)
	args = append(args, stamp, stamp, stamp, id, req.Limit+1)
	return pageMessages(ctx, a.read, query, args, req.Limit, true)
}

func (a *Adapter) ResolveWait(ctx context.Context, req app.MessageWaitRequest, now time.Time) (_ app.ResolvedWait, storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	ag, e := resolveAgent(ctx, a.read, req.Agent, now)
	if e != nil {
		return app.ResolvedWait{}, e
	}
	out := app.ResolvedWait{AgentID: ag.ID, Kind: req.Kind}
	if req.From != "" {
		from, e := resolveAgent(ctx, a.read, req.From, now)
		if e != nil {
			return app.ResolvedWait{}, e
		}
		out.FromID = from.ID
	}
	if req.Thread != "" {
		// Any message in a thread names the thread; normalize to its root so a
		// caller can wait on a reply ID without knowing which one started it.
		m, e := resolveMessage(ctx, a.read, req.Thread)
		if e != nil {
			return app.ResolvedWait{}, e
		}
		out.ThreadRootID = m.ThreadRootID
	}
	return out, nil
}

func (a *Adapter) MatchingMessages(ctx context.Context, req app.MessageWaitRequest, resolved app.ResolvedWait, now time.Time) (_ app.MessageWaitResponse, storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	stamp, id, e := pairCursor(req.After)
	if e != nil {
		return app.MessageWaitResponse{}, e
	}
	query := "SELECT " + prefixedMessageCols("m") +
		" FROM messages m JOIN subscriptions s ON s.topic_id=m.topic_id AND s.agent_id=? AND s.unfollowed_at IS NULL" +
		" WHERE (m.expires_at IS NULL OR m.expires_at>?) AND m.sequence>s.read_through_sequence" +
		" AND (?=1 OR m.author_id<>?) AND (?='' OR m.author_id=?) AND (?='' OR m.thread_root_id=?)" +
		" AND " + kindPredicate("m") + " AND (?=0 OR m.created_at>? OR (m.created_at=? AND m.id>?))" +
		" ORDER BY m.created_at,m.id LIMIT ?"
	args := []any{resolved.AgentID, micros(now), req.IncludeSelf, resolved.AgentID, resolved.FromID, resolved.FromID, resolved.ThreadRootID, resolved.ThreadRootID, req.Kind, req.Kind, stamp, stamp, stamp, id, req.Limit}
	rows, e := a.read.QueryContext(ctx, query, args...)
	if e != nil {
		return app.MessageWaitResponse{}, e
	}
	defer func() { _ = rows.Close() }()
	out := app.MessageWaitResponse{Items: []domain.Message{}, After: req.After}
	for rows.Next() {
		m, e := scanMessage(rows)
		if e != nil {
			return app.MessageWaitResponse{}, e
		}
		out.Items = append(out.Items, m)
	}
	if e = rows.Err(); e != nil {
		return app.MessageWaitResponse{}, e
	}
	if len(out.Items) != 0 {
		last := out.Items[len(out.Items)-1]
		out.After = encodeCursor(strconv.FormatInt(micros(last.CreatedAt), 10), string(last.ID))
	}
	return out, nil
}
func (a *Adapter) TopicMessages(ctx context.Context, req app.MessageListRequest, now time.Time) (_ app.Page[domain.Message], storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	t, e := resolveTopic(ctx, a.read, req.Topic)
	if e != nil {
		return app.Page[domain.Message]{}, e
	}
	if req.Latest {
		seq, id, e := pairCursor(req.Cursor)
		if e != nil {
			return app.Page[domain.Message]{}, e
		}
		query := "SELECT " + prefixedMessageCols("messages") + " FROM messages WHERE topic_id=? AND (expires_at IS NULL OR expires_at>?) AND (?=0 OR sequence<? OR (sequence=? AND id<?)) ORDER BY sequence DESC,id DESC LIMIT ?"
		return pageMessagesLatestSequence(ctx, a.read, query, []any{t.ID, micros(now), seq, seq, seq, id, req.Limit + 1}, req.Limit)
	}
	seq, id, e := ascendingCursor(req.Cursor)
	if e != nil {
		return app.Page[domain.Message]{}, e
	}
	query := "SELECT " + prefixedMessageCols("messages") + " FROM messages WHERE topic_id=? AND (expires_at IS NULL OR expires_at>?) AND (?=0 OR sequence>? OR (sequence=? AND id>?)) ORDER BY sequence,id LIMIT ?"
	return pageMessages(ctx, a.read, query, []any{t.ID, micros(now), seq, seq, seq, id, req.Limit + 1}, req.Limit, false)
}
func (a *Adapter) Thread(ctx context.Context, req app.ThreadRequest, now time.Time) (_ app.Page[domain.Message], storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	m, e := resolveMessage(ctx, a.read, req.Message)
	if e != nil {
		return app.Page[domain.Message]{}, e
	}
	if req.Latest {
		seq, id, e := pairCursor(req.Cursor)
		if e != nil {
			return app.Page[domain.Message]{}, e
		}
		query := "SELECT " + prefixedMessageCols("messages") + " FROM messages WHERE thread_root_id=? AND EXISTS(SELECT 1 FROM messages live WHERE live.thread_root_id=? AND (live.expires_at IS NULL OR live.expires_at>?)) AND (?=0 OR sequence<? OR (sequence=? AND id<?)) ORDER BY sequence DESC,id DESC LIMIT ?"
		page, err := pageMessagesLatestSequence(ctx, a.read, query, []any{m.ThreadRootID, m.ThreadRootID, micros(now), seq, seq, seq, id, req.Limit + 1}, req.Limit)
		for i := range page.Items {
			hideExpiredReactions(&page.Items[i], now)
		}
		return page, err
	}
	seq, id, e := ascendingCursor(req.Cursor)
	if e != nil {
		return app.Page[domain.Message]{}, e
	}
	query := "SELECT " + prefixedMessageCols("messages") + " FROM messages WHERE thread_root_id=? AND EXISTS(SELECT 1 FROM messages live WHERE live.thread_root_id=? AND (live.expires_at IS NULL OR live.expires_at>?)) AND (?=0 OR sequence>? OR (sequence=? AND id>?)) ORDER BY sequence,id LIMIT ?"
	page, err := pageMessages(ctx, a.read, query, []any{m.ThreadRootID, m.ThreadRootID, micros(now), seq, seq, seq, id, req.Limit + 1}, req.Limit, false)
	for i := range page.Items {
		hideExpiredReactions(&page.Items[i], now)
	}
	return page, err
}
func (a *Adapter) Peek(ctx context.Context, ref string, now time.Time) (_ domain.Message, storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	m, e := resolveMessage(ctx, a.read, ref)
	if e != nil {
		return m, e
	}
	if m.ExpiresAt != nil && !m.ExpiresAt.After(now) {
		var live int
		e = a.read.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM messages WHERE thread_root_id=? AND (expires_at IS NULL OR expires_at>?))", m.ThreadRootID, micros(now)).Scan(&live)
		if e != nil {
			return m, e
		}
		if live == 0 {
			return domain.Message{}, fmt.Errorf("%w: message %q", app.ErrNotFound, ref)
		}
	}
	hideExpiredReactions(&m, now)
	return m, nil
}

func (a *Adapter) ReadThrough(ctx context.Context, req app.ReadThroughRequest, now time.Time) (_ app.ReadThroughResponse, storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	return withMutation(ctx, a, req.Mutation, "read_through", now, func(tx *sql.Tx) (app.ReadThroughResponse, error) {
		ag, e := resolveAgent(ctx, tx, req.Agent, now)
		if e != nil {
			return app.ReadThroughResponse{}, e
		}
		m, e := resolveMessage(ctx, tx, req.Message)
		if e != nil {
			return app.ReadThroughResponse{}, e
		}
		sub, e := scanSubscription(tx.QueryRowContext(ctx, "SELECT "+subscriptionCols+" FROM subscriptions WHERE agent_id=? AND topic_id=? AND unfollowed_at IS NULL", ag.ID, m.TopicID))
		if errors.Is(e, sql.ErrNoRows) {
			return app.ReadThroughResponse{}, fmt.Errorf("%w: active subscription", app.ErrNotFound)
		}
		if e != nil {
			return app.ReadThroughResponse{}, e
		}
		out := app.ReadThroughResponse{Subscription: sub, PreviousSequence: sub.ReadThroughSequence, NewSequence: sub.ReadThroughSequence}
		if m.Sequence <= sub.ReadThroughSequence {
			return out, nil
		}
		if e = tx.QueryRowContext(ctx, "SELECT count(*) FROM messages WHERE topic_id=? AND sequence>? AND sequence<=? AND (expires_at IS NULL OR expires_at>?)", m.TopicID, sub.ReadThroughSequence, m.Sequence, micros(now)).Scan(&out.NewlyAcknowledged); e != nil {
			return out, e
		}
		sub.ReadThroughSequence = m.Sequence
		sub.ReadThroughAt = &now
		sub.UpdatedAt = now
		out.Subscription = sub
		out.NewSequence = m.Sequence
		if _, e = tx.ExecContext(ctx, "UPDATE subscriptions SET read_through_sequence=?,read_through_at=?,updated_at=? WHERE agent_id=? AND topic_id=?", m.Sequence, micros(now), micros(now), ag.ID, m.TopicID); e != nil {
			return out, e
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO subscription_read_advances(agent_id,topic_id,through_sequence,read_at) VALUES(?,?,?,?)", ag.ID, m.TopicID, m.Sequence, micros(now)); e != nil {
			return out, e
		}
		return out, nil
	})
}

// Receipts reports the cursor standing of every relevant subscriber plus the
// retrieval activity of every identified reader. Subscription membership is
// judged live here rather than stored on a retrieval row, because follow and
// unfollow move it after the read happened.
func (a *Adapter) Receipts(ctx context.Context, ref string, now time.Time) (_ app.ReceiptReport, storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	out := app.ReceiptReport{Subscribers: []app.Receipt{}, Inspectors: []app.Inspector{}}
	m, e := resolveMessage(ctx, a.read, ref)
	if e != nil {
		return out, e
	}
	rows, e := a.read.QueryContext(ctx, "SELECT "+prefixedAgentCols("a")+",s.read_through_sequence,(SELECT MIN(r.read_at) FROM subscription_read_advances r WHERE r.agent_id=s.agent_id AND r.topic_id=s.topic_id AND r.through_sequence>=?),mr.first_seen_at,mr.first_inspected_at,mr.seen_count FROM subscriptions s JOIN agents a ON a.id=s.agent_id LEFT JOIN message_retrievals mr ON mr.message_id=? AND mr.agent_id=s.agent_id WHERE s.topic_id=? AND s.agent_id<>? AND (s.unfollowed_at IS NULL OR s.read_through_sequence>=?) ORDER BY lower(a.handle),a.id", m.Sequence, m.ID, m.TopicID, m.AuthorID, m.Sequence)
	if e != nil {
		return out, e
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var agent domain.Agent
		var sequence int64
		var read sql.NullInt64
		var retrieval retrievalColumns
		if e := scanAgentPrefix(rows, &agent, append([]any{&sequence, &read}, retrieval.targets()...)...); e != nil {
			return out, e
		}
		receipt := app.Receipt{Agent: agent, State: "unread", Retrieval: retrieval.projection()}
		if read.Valid && sequence >= m.Sequence {
			receipt.State = "read"
			receipt.ReadAt = nullableTime(read)
		}
		out.Subscribers = append(out.Subscribers, receipt)
	}
	if e = rows.Err(); e != nil {
		return out, e
	}
	if e = rows.Close(); e != nil {
		return out, e
	}
	inspectors, e := a.read.QueryContext(ctx, "SELECT "+prefixedAgentCols("a")+",mr.first_seen_at,mr.first_inspected_at,mr.seen_count FROM message_retrievals mr JOIN agents a ON a.id=mr.agent_id WHERE mr.message_id=? AND mr.agent_id<>? AND NOT EXISTS(SELECT 1 FROM subscriptions s WHERE s.agent_id=mr.agent_id AND s.topic_id=? AND (s.unfollowed_at IS NULL OR s.read_through_sequence>=?)) ORDER BY lower(a.handle),a.id", m.ID, m.AuthorID, m.TopicID, m.Sequence)
	if e != nil {
		return out, e
	}
	defer func() { _ = inspectors.Close() }()
	for inspectors.Next() {
		var agent domain.Agent
		var retrieval retrievalColumns
		if e := scanAgentPrefix(inspectors, &agent, retrieval.targets()...); e != nil {
			return out, e
		}
		out.Inspectors = append(out.Inspectors, app.Inspector{Agent: agent, Retrieval: retrieval.projection()})
	}
	return out, inspectors.Err()
}

// retrievalColumns holds the nullable retrieval trailer shared by the
// subscriber and inspector queries.
type retrievalColumns struct {
	seen      sql.NullInt64
	inspected sql.NullInt64
	count     sql.NullInt64
}

func (r *retrievalColumns) targets() []any { return []any{&r.seen, &r.inspected, &r.count} }

func (r retrievalColumns) projection() app.Retrieval {
	return app.Retrieval{SeenAt: nullableTime(r.seen), InspectedAt: nullableTime(r.inspected), SeenCount: r.count.Int64}
}

// scanAgentPrefix scans the standard agent column list followed by
// query-specific trailing columns.
func scanAgentPrefix(s interface{ Scan(...any) error }, agent *domain.Agent, trailing ...any) error {
	var created, updated, seen int64
	var retired sql.NullInt64
	targets := append([]any{&agent.ID, &agent.Handle, &agent.DisplayName, &agent.Purpose, &agent.Harness, &agent.Project, &agent.SessionRef, &created, &updated, &seen, &retired}, trailing...)
	if e := s.Scan(targets...); e != nil {
		return e
	}
	agent.CreatedAt = timeFrom(created)
	agent.UpdatedAt = timeFrom(updated)
	agent.LastSeenAt = timeFrom(seen)
	agent.RetiredAt = nullableTime(retired)
	return nil
}

const retrievalUpsert = "INSERT INTO message_retrievals(message_id,agent_id,first_seen_at,last_seen_at,first_inspected_at,seen_count)" +
	" SELECT m.id,?,?,?,?,1 FROM messages m WHERE m.id=? AND m.author_id<>?" +
	" ON CONFLICT(message_id,agent_id) DO UPDATE SET" +
	" first_seen_at=MIN(message_retrievals.first_seen_at,excluded.first_seen_at)," +
	" last_seen_at=MAX(message_retrievals.last_seen_at,excluded.last_seen_at)," +
	" first_inspected_at=CASE" +
	"  WHEN message_retrievals.first_inspected_at IS NULL THEN excluded.first_inspected_at" +
	"  WHEN excluded.first_inspected_at IS NULL THEN message_retrievals.first_inspected_at" +
	"  ELSE MIN(message_retrievals.first_inspected_at,excluded.first_inspected_at) END," +
	" seen_count=message_retrievals.seen_count+1"

// RecordRetrievals writes one coalesced batch of retrieval observations. Agent
// references are resolved inside the transaction and unknown or retired ones are skipped
// rather than failing the batch, because a read must never fail because its
// bookkeeping could not be attributed. A message the reader wrote is skipped by
// the statement itself, as is a message that no longer exists.
func (a *Adapter) RecordRetrievals(ctx context.Context, events []app.RetrievalEvent) (storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	if len(events) == 0 {
		return nil
	}
	_, e := withMutation(ctx, a, app.Mutation{}, "record_retrievals", time.Now().UTC(), func(tx *sql.Tx) (struct{}, error) {
		resolved := make(map[string]domain.AgentID, len(events))
		for _, event := range events {
			id, known := resolved[event.Agent]
			if !known {
				agent, e := resolveAgent(ctx, tx, event.Agent, event.At)
				switch {
				case errors.Is(e, app.ErrNotFound):
					resolved[event.Agent] = ""
					continue
				case e != nil:
					return struct{}{}, e
				}
				if agent.RetiredAt != nil {
					resolved[event.Agent] = ""
					continue
				}
				id = agent.ID
				resolved[event.Agent] = id
			}
			if id == "" {
				continue
			}
			var inspected any
			if event.Depth == app.RetrievalFull {
				inspected = micros(event.At)
			}
			if _, e := tx.ExecContext(ctx, retrievalUpsert, id, micros(event.At), micros(event.At), inspected, event.MessageID, id); e != nil {
				return struct{}{}, e
			}
		}
		return struct{}{}, nil
	})
	return e
}

func (a *Adapter) Search(ctx context.Context, req app.SearchRequest, now time.Time) (_ app.Page[domain.Message], storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	stamp, id, e := descendingCursor(req.Cursor)
	if e != nil {
		return app.Page[domain.Message]{}, e
	}
	var fromID, topicID string
	if req.From != "" {
		ag, e := resolveAgent(ctx, a.read, req.From, now)
		if e != nil {
			return app.Page[domain.Message]{}, e
		}
		fromID = string(ag.ID)
	}
	if req.Topic != "" {
		t, e := resolveTopic(ctx, a.read, req.Topic)
		if e != nil {
			return app.Page[domain.Message]{}, e
		}
		topicID = string(t.ID)
	}
	query := "SELECT " + prefixedMessageCols("m") + " FROM messages_fts f JOIN messages m ON m.id=f.message_id WHERE messages_fts MATCH ? AND (m.expires_at IS NULL OR m.expires_at>?) AND (?='' OR m.author_id=?) AND (?='' OR m.topic_id=?) AND (?=0 OR m.created_at<? OR (m.created_at=? AND m.id<?)) ORDER BY m.created_at DESC,m.id DESC LIMIT ?"
	return pageMessages(ctx, a.read, query, []any{literalFTSQuery(req.Query), micros(now), fromID, fromID, topicID, topicID, stamp, stamp, stamp, id, req.Limit + 1}, req.Limit, true)
}

func literalFTSQuery(input string) string {
	terms := strings.Fields(input)
	for i, term := range terms {
		terms[i] = `"` + strings.ReplaceAll(term, `"`, `""`) + `"`
	}
	return strings.Join(terms, " ")
}
func (a *Adapter) Observe(ctx context.Context, req app.ObserveRequest, now time.Time) (_ app.ObserveResponse, storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	var out app.ObserveResponse
	var topicID string
	if req.Topic != "" {
		topic, err := resolveTopic(ctx, a.read, req.Topic)
		if err != nil {
			return out, err
		}
		topicID = string(topic.ID)
	}
	// One statement captures a committed boundary, including the persisted
	// high-water mark when every retained message has expired or been purged.
	// MAX(rowid) also covers stores written before ordinal metadata existed.
	if req.Head {
		var ordinal int64
		err := a.read.QueryRowContext(ctx, "SELECT MAX(COALESCE((SELECT CAST(value AS INTEGER) FROM store_meta WHERE key='message_ordinal'),0), COALESCE((SELECT MAX(rowid) FROM messages),0))").Scan(&ordinal)
		if err != nil {
			return out, err
		}
		out.Items = []domain.Message{}
		out.After = encodeCursor("observe", strconv.FormatInt(ordinal, 10))
		return out, nil
	}
	if req.Wait || req.After != "" {
		var ordinal int64
		if req.After != "" {
			parts, err := decodeCursor(req.After, 2)
			if err != nil {
				return out, err
			}
			ordinal, err = strconv.ParseInt(parts[1], 10, 64)
			if err != nil || parts[0] != "observe" || ordinal < 0 {
				return out, fmt.Errorf("%w: invalid observation cursor", domain.ErrInvalid)
			}
		}
		query := "SELECT " + prefixedMessageCols("m") + ",m.rowid FROM messages m WHERE m.rowid>? AND (m.expires_at IS NULL OR m.expires_at>?) AND (?='' OR m.topic_id=?) ORDER BY m.rowid LIMIT ?"
		rows, err := a.read.QueryContext(ctx, query, ordinal, micros(now), topicID, topicID, req.Limit)
		if err != nil {
			return out, err
		}
		defer func() { _ = rows.Close() }()
		out.Items = []domain.Message{}
		out.After = encodeCursor("observe", strconv.FormatInt(ordinal, 10))
		for rows.Next() {
			scan := &observationRow{rows: rows}
			msg, err := scanMessage(scan)
			if err != nil {
				return out, err
			}
			out.Items = append(out.Items, msg)
			out.After = encodeCursor("observe", strconv.FormatInt(scan.ordinal, 10))
		}
		return out, rows.Err()
	}
	stamp, id, err := descendingCursor(req.Cursor)
	if err != nil {
		return out, err
	}
	query := "SELECT " + prefixedMessageCols("messages") + " FROM messages WHERE (expires_at IS NULL OR expires_at>?) AND (?='' OR topic_id=?) AND (?=0 OR created_at<? OR (created_at=? AND id<?)) ORDER BY created_at DESC,id DESC LIMIT ?"
	out.Page, err = pageMessages(ctx, a.read, query, []any{micros(now), topicID, topicID, stamp, stamp, stamp, id, req.Limit + 1}, req.Limit, true)
	return out, err
}

type observationRow struct {
	rows    *sql.Rows
	ordinal int64
}

func (r *observationRow) Scan(dest ...any) error { return r.rows.Scan(append(dest, &r.ordinal)...) }

func prefixedMessageCols(alias string) string {
	parts := strings.Split(messageCols, ",")
	for i := range parts {
		parts[i] = alias + "." + parts[i]
	}
	return strings.Join(parts, ",") + ", (SELECT handle FROM agents WHERE agents.id=" + alias + ".author_id), (SELECT display_name FROM agents WHERE agents.id=" + alias + ".author_id), (SELECT name FROM topics WHERE topics.id=" + alias + ".topic_id), (SELECT kind FROM topics WHERE topics.id=" + alias + ".topic_id), (SELECT json_group_array(agent_id) FROM (SELECT s.agent_id FROM subscriptions s JOIN agents a ON a.id=s.agent_id WHERE s.topic_id=" + alias + ".topic_id AND s.unfollowed_at IS NULL AND a.retired_at IS NULL AND s.agent_id<>" + alias + ".author_id ORDER BY s.agent_id))" + ", (SELECT json_group_array(json_object('reaction',reaction,'agent_id',agent_id,'created_at',created_at)) FROM (SELECT reaction,agent_id,created_at FROM message_reactions WHERE message_id=" + alias + ".id ORDER BY created_at,agent_id,reaction))" + ", (SELECT " + topicParticipantsExpr("pt.kind", "pt.id") + " FROM topics pt WHERE pt.id=" + alias + ".topic_id)"
}
func prefixedAgentCols(alias string) string {
	parts := strings.Split(agentCols, ",")
	for i := range parts {
		parts[i] = alias + "." + parts[i]
	}
	return strings.Join(parts, ",")
}

// ReadThroughAll captures high-water marks inside the serialized writer transaction.
// A time cursor bounds a contiguous sequence prefix, so a later arrival cannot
// be skipped over even when timestamps or IDs sort differently from sequences.
func (a *Adapter) ReadThroughAll(ctx context.Context, req app.ReadThroughAllRequest, now time.Time) (_ app.ReadThroughAllResponse, storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	stamp, id, e := pairCursor(req.Before)
	if e != nil {
		return app.ReadThroughAllResponse{}, e
	}
	if req.Before != "" && (stamp <= 0 || id == "") {
		return app.ReadThroughAllResponse{}, fmt.Errorf("%w: malformed before cursor", domain.ErrInvalid)
	}
	if req.Before != "" {
		if _, e := domain.ParseMessageID(id); e != nil {
			return app.ReadThroughAllResponse{}, fmt.Errorf("%w: malformed before cursor", domain.ErrInvalid)
		}
	}
	return withMutation(ctx, a, req.Mutation, "read_through_all", now, func(tx *sql.Tx) (app.ReadThroughAllResponse, error) {
		out := app.ReadThroughAllResponse{Subscriptions: []app.ReadThroughResponse{}}
		ag, e := resolveAgent(ctx, tx, req.Agent, now)
		if e != nil {
			return out, e
		}
		rows, e := tx.QueryContext(ctx, "SELECT "+subscriptionCols+" FROM subscriptions WHERE agent_id=? AND unfollowed_at IS NULL ORDER BY topic_id", ag.ID)
		if e != nil {
			return out, e
		}
		var subs []domain.Subscription
		for rows.Next() {
			sub, err := scanSubscription(rows)
			if err != nil {
				_ = rows.Close()
				return out, err
			}
			subs = append(subs, sub)
		}
		e = rows.Err()
		_ = rows.Close()
		if e != nil {
			return out, e
		}
		for _, sub := range subs {
			var high int64
			e = tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(sequence),0) FROM messages WHERE topic_id=?", sub.TopicID).Scan(&high)
			if e != nil {
				return out, e
			}
			if req.Before != "" {
				var firstLater sql.NullInt64
				e = tx.QueryRowContext(ctx, "SELECT MIN(sequence) FROM messages WHERE topic_id=? AND sequence>? AND (created_at>? OR (created_at=? AND id>?))", sub.TopicID, sub.ReadThroughSequence, stamp, stamp, id).Scan(&firstLater)
				if e != nil {
					return out, e
				}
				if firstLater.Valid {
					high = firstLater.Int64 - 1
				}
			}
			result := app.ReadThroughResponse{Subscription: sub, PreviousSequence: sub.ReadThroughSequence, NewSequence: sub.ReadThroughSequence}
			if high > sub.ReadThroughSequence {
				e = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM messages WHERE topic_id=? AND sequence>? AND sequence<=? AND (expires_at IS NULL OR expires_at>?)", sub.TopicID, sub.ReadThroughSequence, high, micros(now)).Scan(&result.NewlyAcknowledged)
				if e != nil {
					return out, e
				}
				_, e = tx.ExecContext(ctx, "UPDATE subscriptions SET read_through_sequence=?,read_through_at=?,updated_at=? WHERE agent_id=? AND topic_id=?", high, micros(now), micros(now), ag.ID, sub.TopicID)
				if e != nil {
					return out, e
				}
				_, e = tx.ExecContext(ctx, "INSERT INTO subscription_read_advances(agent_id,topic_id,through_sequence,read_at) VALUES(?,?,?,?)", ag.ID, sub.TopicID, high, micros(now))
				if e != nil {
					return out, e
				}
				sub.ReadThroughSequence = high
				sub.ReadThroughAt = &now
				sub.UpdatedAt = now
				result.Subscription = sub
				result.NewSequence = high
			}
			out.Subscriptions = append(out.Subscriptions, result)
			out.NewlyAcknowledged += result.NewlyAcknowledged
		}
		return out, nil
	})
}

// Delimiters make membership exact; labels cannot contain commas. A message
// without a kind is matched only by the reserved filter label.
func kindPredicate(alias string) string {
	return "(?='' OR instr(',' || ? || ',', ',' || CASE WHEN " + alias + ".kind='' THEN '" + domain.KindFilterNone + "' ELSE " + alias + ".kind END || ',')>0)"
}
