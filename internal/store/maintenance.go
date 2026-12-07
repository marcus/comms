package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/marcus/comms/internal/app"
	"github.com/marcus/comms/internal/domain"
)

func (a *Adapter) RetentionStatus(ctx context.Context, now time.Time) (_ app.RetentionStatus, storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	var out app.RetentionStatus
	// One read transaction gives the counts and the latest run the same
	// snapshot, so a purge committing in between cannot tear the status.
	tx, e := a.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return out, e
	}
	defer func() { _ = tx.Rollback() }()
	e = tx.QueryRowContext(ctx, "SELECT COALESCE(sum(CASE WHEN expires_at IS NULL OR expires_at>? THEN 1 ELSE 0 END),0),COALESCE(sum(CASE WHEN expires_at<=? THEN 1 ELSE 0 END),0),COALESCE(sum(CASE WHEN NOT EXISTS(SELECT 1 FROM messages live WHERE live.thread_root_id=messages.thread_root_id AND (live.expires_at IS NULL OR live.expires_at>?)) THEN 1 ELSE 0 END),0) FROM messages", micros(now), micros(now), micros(now)).Scan(&out.LiveMessages, &out.ExpiredMessages, &out.PurgeableMessages)
	if e != nil {
		return out, e
	}
	var run app.PurgeRun
	var started int64
	var completed sql.NullInt64
	e = tx.QueryRowContext(ctx, "SELECT id,started_at,completed_at,removed_messages,error FROM purge_runs ORDER BY started_at DESC,id DESC LIMIT 1").Scan(&run.ID, &started, &completed, &run.RemovedMessages, &run.Error)
	if e == nil {
		run.StartedAt = timeFrom(started)
		run.CompletedAt = nullableTime(completed)
		out.LastRun = &run
	} else if !errors.Is(e, sql.ErrNoRows) {
		return out, e
	}
	return out, nil
}

func (a *Adapter) Purge(ctx context.Context, req app.PurgeRequest, id domain.PurgeRunID, now time.Time) (_ app.PurgeRun, storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	return withMutation(ctx, a, req.Mutation, "purge", now, func(tx *sql.Tx) (app.PurgeRun, error) {
		run := app.PurgeRun{ID: id, StartedAt: now}
		// A thread is eligible once every message in it expired at or before
		// the cutoff. Manual purges use now; the automatic purge moves it back.
		cutoff := now
		if req.Before != nil && req.Before.Before(now) {
			cutoff = *req.Before
		}
		var count int64
		e := tx.QueryRowContext(ctx, "SELECT count(*) FROM messages m WHERE NOT EXISTS(SELECT 1 FROM messages live WHERE live.thread_root_id=m.thread_root_id AND (live.expires_at IS NULL OR live.expires_at>?))", micros(cutoff)).Scan(&count)
		if e != nil {
			return run, e
		}
		run.RemovedMessages = count
		completed := now
		run.CompletedAt = &completed
		if req.DryRun {
			return run, nil
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO purge_runs(id,started_at,removed_messages,error) VALUES(?,?,0,'')", id, micros(now)); e != nil {
			return run, e
		}
		if _, e = tx.ExecContext(ctx, "DELETE FROM messages_fts WHERE message_id IN (SELECT id FROM messages m WHERE NOT EXISTS(SELECT 1 FROM messages live WHERE live.thread_root_id=m.thread_root_id AND (live.expires_at IS NULL OR live.expires_at>?)))", micros(cutoff)); e != nil {
			return run, e
		}
		result, e := tx.ExecContext(ctx, "DELETE FROM messages AS m WHERE NOT EXISTS(SELECT 1 FROM messages live WHERE live.thread_root_id=m.thread_root_id AND (live.expires_at IS NULL OR live.expires_at>?))", micros(cutoff))
		if e != nil {
			return run, e
		}
		run.RemovedMessages, e = result.RowsAffected()
		if e != nil {
			return run, e
		}
		// A recorded mutation response is a full copy of what it created,
		// message body included. Keep it only for the replay window, so purged
		// content does not survive here and the table stays bounded.
		if _, e = tx.ExecContext(ctx, "DELETE FROM idempotency_keys WHERE created_at<=?", micros(now.Add(-app.IdempotencyRetention))); e != nil {
			return run, e
		}
		_, e = tx.ExecContext(ctx, "UPDATE purge_runs SET completed_at=?,removed_messages=? WHERE id=?", micros(now), run.RemovedMessages, id)
		return run, e
	})
}

func (a *Adapter) Snapshot(ctx context.Context) (_ app.Snapshot, storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	out := app.Snapshot{StoreID: a.storeID, Agents: []domain.Agent{}, Aliases: []app.AliasRecord{}, AgentExternalRefs: []app.ExternalAgentRefRecord{}, Topics: []domain.Topic{}, TopicExternalRefs: []app.ExternalTopicRefRecord{}, Subscriptions: []domain.Subscription{}, Messages: []domain.Message{}, Retrievals: []app.RetrievalRecord{}, ReactionEvents: []domain.ReactionEvent{}}
	rows, e := a.read.QueryContext(ctx, "SELECT "+agentCols+" FROM agents ORDER BY id")
	if e != nil {
		return out, e
	}
	for rows.Next() {
		v, e := scanAgent(rows)
		if e != nil {
			_ = rows.Close()
			return out, e
		}
		out.Agents = append(out.Agents, v)
	}
	if e = rows.Close(); e != nil {
		return out, e
	}
	rows, e = a.read.QueryContext(ctx, "SELECT handle,agent_id,expires_at FROM agent_aliases ORDER BY lower(handle),agent_id")
	if e != nil {
		return out, e
	}
	for rows.Next() {
		var v app.AliasRecord
		var at int64
		if e = rows.Scan(&v.Handle, &v.AgentID, &at); e != nil {
			_ = rows.Close()
			return out, e
		}
		v.ExpiresAt = timeFrom(at)
		out.Aliases = append(out.Aliases, v)
	}
	_ = rows.Close()
	rows, e = a.read.QueryContext(ctx, "SELECT namespace,external_key,agent_id FROM agent_external_refs ORDER BY namespace,external_key")
	if e != nil {
		return out, e
	}
	for rows.Next() {
		var v app.ExternalAgentRefRecord
		if e = rows.Scan(&v.ExternalRef.Namespace, &v.ExternalRef.Key, &v.AgentID); e != nil {
			_ = rows.Close()
			return out, e
		}
		out.AgentExternalRefs = append(out.AgentExternalRefs, v)
	}
	_ = rows.Close()
	rows, e = a.read.QueryContext(ctx, "SELECT "+topicCols+", "+topicParticipantsExpr("topics.kind", "topics.id")+" FROM topics ORDER BY id")
	if e != nil {
		return out, e
	}
	for rows.Next() {
		v, e := scanTopicWithParticipants(rows)
		if e != nil {
			_ = rows.Close()
			return out, e
		}
		out.Topics = append(out.Topics, v)
	}
	_ = rows.Close()
	rows, e = a.read.QueryContext(ctx, "SELECT namespace,external_key,topic_id FROM topic_external_refs ORDER BY namespace,external_key")
	if e != nil {
		return out, e
	}
	for rows.Next() {
		var v app.ExternalTopicRefRecord
		if e = rows.Scan(&v.ExternalRef.Namespace, &v.ExternalRef.Key, &v.TopicID); e != nil {
			_ = rows.Close()
			return out, e
		}
		out.TopicExternalRefs = append(out.TopicExternalRefs, v)
	}
	_ = rows.Close()
	rows, e = a.read.QueryContext(ctx, "SELECT "+subscriptionCols+" FROM subscriptions ORDER BY agent_id,topic_id")
	if e != nil {
		return out, e
	}
	for rows.Next() {
		v, e := scanSubscription(rows)
		if e != nil {
			_ = rows.Close()
			return out, e
		}
		out.Subscriptions = append(out.Subscriptions, v)
	}
	_ = rows.Close()
	rows, e = a.read.QueryContext(ctx, "SELECT "+prefixedMessageCols("messages")+" FROM messages ORDER BY topic_id,sequence,id")
	if e != nil {
		return out, e
	}
	for rows.Next() {
		v, e := scanMessage(rows)
		if e != nil {
			_ = rows.Close()
			return out, e
		}
		out.Messages = append(out.Messages, v)
	}
	if e = rows.Close(); e != nil {
		return out, e
	}
	rows, e = a.read.QueryContext(ctx, "SELECT message_id,agent_id,first_seen_at,last_seen_at,first_inspected_at,seen_count FROM message_retrievals ORDER BY message_id,agent_id")
	if e != nil {
		return out, e
	}
	for rows.Next() {
		var v app.RetrievalRecord
		var first, last int64
		var inspected sql.NullInt64
		if e = rows.Scan(&v.MessageID, &v.AgentID, &first, &last, &inspected, &v.SeenCount); e != nil {
			_ = rows.Close()
			return out, e
		}
		v.FirstSeenAt = timeFrom(first)
		v.LastSeenAt = timeFrom(last)
		v.FirstInspectedAt = nullableTime(inspected)
		out.Retrievals = append(out.Retrievals, v)
	}
	if e = rows.Close(); e != nil {
		return out, e
	}
	rows, e = a.read.QueryContext(ctx, "SELECT "+reactionEventCols+" FROM reaction_events e JOIN messages m ON m.id=e.message_id ORDER BY e.id")
	if e != nil {
		return out, e
	}
	for rows.Next() {
		event, err := scanReactionEvent(rows)
		if err != nil {
			_ = rows.Close()
			return out, err
		}
		out.ReactionEvents = append(out.ReactionEvents, event)
	}
	if e = rows.Err(); e != nil {
		_ = rows.Close()
		return out, e
	}
	if e = rows.Close(); e != nil {
		return out, e
	}
	return out, nil
}

func (a *Adapter) Doctor(ctx context.Context) (_ app.DoctorReport, storageErr error) {
	defer func() { storageErr = translate(storageErr) }()
	out := app.DoctorReport{Healthy: true, Checks: map[string]string{}}
	var integrity string
	if e := a.read.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&integrity); e != nil {
		return out, e
	}
	out.Checks["sqlite_integrity"] = "ok"
	if integrity != "ok" {
		out.Checks["sqlite_integrity"] = "failed"
		out.Healthy = false
	}
	var mode string
	if e := a.read.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); e != nil {
		return out, e
	}
	out.Checks["journal_mode"] = mode
	if mode != "wal" {
		out.Healthy = false
	}
	var version int
	if e := a.read.QueryRowContext(ctx, "SELECT max(version) FROM schema_migrations").Scan(&version); e != nil {
		return out, e
	}
	out.Checks["schema_version"] = fmt.Sprint(version)
	if version != schemaVersion {
		out.Healthy = false
	}
	return out, nil
}
