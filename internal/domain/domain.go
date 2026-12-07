// Package domain defines Comms' transport- and persistence-independent model.
package domain

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
)

const (
	DefaultRetention = 7 * 24 * time.Hour
	AliasLifetime    = 7 * 24 * time.Hour
	MaxDisplayName   = 128
	MaxHandle        = 64
	MaxTopicName     = 128
	MaxPurpose       = 1024
	MaxSessionField  = 1024
	MaxDescription   = 2048
	MaxTitle         = 512
	MaxBody          = 1 << 20
	MaxMetadata      = 16 << 10
)

var (
	ErrInvalid = errors.New("invalid domain value")
	handleRE   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
	idEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)
)

type AgentID string
type TopicID string
type MessageID string
type PurgeRunID string
type ServerInstanceID string

func NewAgentID() (AgentID, error)       { v, e := newID("agt_"); return AgentID(v), e }
func NewTopicID() (TopicID, error)       { v, e := newID("top_"); return TopicID(v), e }
func NewMessageID() (MessageID, error)   { v, e := newID("msg_"); return MessageID(v), e }
func NewPurgeRunID() (PurgeRunID, error) { v, e := newID("prg_"); return PurgeRunID(v), e }
func NewServerInstanceID() (ServerInstanceID, error) {
	v, e := newID("srv_")
	return ServerInstanceID(v), e
}

func ParseAgentID(v string) (AgentID, error) {
	if err := validateID(v, "agt_"); err != nil {
		return "", err
	}
	return AgentID(v), nil
}
func ParseTopicID(v string) (TopicID, error) {
	if err := validateID(v, "top_"); err != nil {
		return "", err
	}
	return TopicID(v), nil
}
func ParseMessageID(v string) (MessageID, error) {
	if err := validateID(v, "msg_"); err != nil {
		return "", err
	}
	return MessageID(v), nil
}

func newID(prefix string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate id: %w", err)
	}
	return prefix + strings.ToLower(idEncoding.EncodeToString(b)), nil
}

func validateID(v, prefix string) error {
	if !strings.HasPrefix(v, prefix) || len(v) != len(prefix)+26 {
		return fmt.Errorf("%w: malformed %s id", ErrInvalid, strings.TrimSuffix(prefix, "_"))
	}
	raw := v[len(prefix):]
	if raw != strings.ToLower(raw) {
		return fmt.Errorf("%w: id must be lowercase", ErrInvalid)
	}
	b, err := idEncoding.DecodeString(strings.ToUpper(raw))
	if err != nil || len(b) != 16 {
		return fmt.Errorf("%w: malformed id encoding", ErrInvalid)
	}
	return nil
}

type Clock interface{ Now() time.Time }
type UTCClock struct{}

func (UTCClock) Now() time.Time { return time.Now().UTC() }

type FixedClock struct{ Time time.Time }

func (c FixedClock) Now() time.Time { return c.Time.UTC() }

type TopicKind string

const (
	TopicPublic TopicKind = "public"
	TopicDirect TopicKind = "direct"
	TopicGroup  TopicKind = "group"
)

func (k TopicKind) Validate() error {
	if k != TopicPublic && k != TopicDirect && k != TopicGroup {
		return fmt.Errorf("%w: unknown topic kind %q", ErrInvalid, k)
	}
	return nil
}

type Agent struct {
	ID          AgentID        `json:"id"`
	Handle      string         `json:"handle"`
	DisplayName string         `json:"display_name,omitempty"`
	Purpose     string         `json:"purpose,omitempty"`
	Harness     string         `json:"harness,omitempty"`
	Project     string         `json:"project,omitempty"`
	SessionRef  string         `json:"session_ref,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
	LastSeenAt  time.Time      `json:"last_seen_at"`
	RetiredAt   *time.Time     `json:"retired_at,omitempty"`
	Activity    *AgentActivity `json:"activity,omitempty"`
}

// AgentActivity is an advisory daemon-lifetime observation, never a delivery guarantee.
type AgentActivity struct {
	LastWaitAt  *time.Time `json:"last_wait_at,omitempty"`
	LastInboxAt *time.Time `json:"last_inbox_at,omitempty"`
	OpenWaits   int        `json:"open_waits"`
}

func (a Agent) Validate() error {
	if _, err := ParseAgentID(string(a.ID)); err != nil {
		return err
	}
	if err := ValidateHandle(a.Handle); err != nil {
		return err
	}
	for name, value := range map[string]struct {
		value string
		max   int
	}{
		"display_name": {a.DisplayName, MaxDisplayName}, "purpose": {a.Purpose, MaxPurpose},
		"harness": {a.Harness, MaxSessionField}, "project": {a.Project, MaxSessionField}, "session_ref": {a.SessionRef, MaxSessionField},
	} {
		if err := validateUTF8(name, value.value, value.max, true); err != nil {
			return err
		}
	}
	return nil
}

func ValidateHandle(v string) error {
	if len(v) == 0 || len(v) > MaxHandle || !handleRE.MatchString(v) {
		return fmt.Errorf("%w: handle must match [a-zA-Z0-9][a-zA-Z0-9._-]* and be at most %d bytes", ErrInvalid, MaxHandle)
	}
	return nil
}

type ExternalRef struct {
	Namespace string `json:"namespace"`
	Key       string `json:"key"`
}

func (r ExternalRef) Validate() error {
	if err := validateUTF8("external namespace", r.Namespace, 256, false); err != nil {
		return err
	}
	return validateUTF8("external key", r.Key, 2048, false)
}

type Topic struct {
	ID           TopicID    `json:"id"`
	Name         string     `json:"name"`
	Kind         TopicKind  `json:"kind"`
	Description  string     `json:"description,omitempty"`
	NextSequence int64      `json:"next_sequence"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	ArchivedAt   *time.Time `json:"archived_at,omitempty"`
	// Participants is read-time presentation for direct and group topics; it
	// is never persisted and is absent on public topics.
	Participants []TopicParticipant `json:"participants,omitempty"`
}

// TopicParticipant pairs a fixed conversation member's stable ID with its
// current handle, so readers need not decode IDs from a direct topic name.
type TopicParticipant struct {
	ID     AgentID `json:"id"`
	Handle string  `json:"handle"`
}

func (t Topic) Validate() error {
	if _, err := ParseTopicID(string(t.ID)); err != nil {
		return err
	}
	if err := validateUTF8("topic name", t.Name, MaxTopicName, false); err != nil {
		return err
	}
	if err := t.Kind.Validate(); err != nil {
		return err
	}
	return validateUTF8("description", t.Description, MaxDescription, true)
}

type Subscription struct {
	AgentID             AgentID    `json:"agent_id"`
	TopicID             TopicID    `json:"topic_id"`
	FollowedAt          time.Time  `json:"followed_at"`
	UnfollowedAt        *time.Time `json:"unfollowed_at,omitempty"`
	ReadThroughSequence int64      `json:"read_through_sequence"`
	ReadThroughAt       *time.Time `json:"read_through_at,omitempty"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

type AuthorContext struct {
	Harness    string `json:"harness,omitempty"`
	Project    string `json:"project,omitempty"`
	SessionRef string `json:"session_ref,omitempty"`
}

func (c AuthorContext) Validate() error {
	for name, value := range map[string]string{"harness": c.Harness, "project": c.Project, "session_ref": c.SessionRef} {
		if err := validateUTF8(name, value, MaxSessionField, true); err != nil {
			return err
		}
	}
	return nil
}

type MessageTopic struct {
	ID   TopicID   `json:"id"`
	Name string    `json:"name"`
	Kind TopicKind `json:"kind"`
	// Participants lists direct/group members with current handles, ordered by
	// stable ID. Like AuthorHandle it is resolved at read time.
	Participants []TopicParticipant `json:"participants,omitempty"`
}

// Reaction is an annotation, not a message or a read receipt.
type Reaction struct {
	Reaction  string    `json:"reaction"`
	AgentID   AgentID   `json:"agent_id"`
	CreatedAt time.Time `json:"created_at"`
}

// ReactionEvent records one actual addition or removal in commit order.
type ReactionEvent struct {
	ID           int64     `json:"id"`
	Type         string    `json:"type"`
	MessageID    MessageID `json:"message_id"`
	TopicID      TopicID   `json:"topic_id"`
	ThreadRootID MessageID `json:"thread_root_id"`
	AuthorID     AgentID   `json:"author_id"`
	Reaction     Reaction  `json:"reaction"`
	Removed      bool      `json:"removed"`
	CreatedAt    time.Time `json:"created_at"`
}

func ValidateReaction(value string) error {
	if err := validateUTF8("reaction", value, 128, false); err != nil {
		return err
	}
	if strings.TrimSpace(value) != value || strings.TrimSpace(value) == "" {
		return fmt.Errorf("%w: reaction must be a nonempty emoji or short label without surrounding whitespace", ErrInvalid)
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return fmt.Errorf("%w: reaction must not contain control characters", ErrInvalid)
		}
	}
	return nil
}

type Message struct {
	Reactions []Reaction `json:"reactions"`
	// RecipientIDs is a read-time routing projection, not delivery history.
	RecipientIDs []AgentID    `json:"recipient_ids"`
	Topic        MessageTopic `json:"topic"`
	// AuthorHandle and AuthorDisplayName are current read-time presentation.
	AuthorHandle      string          `json:"author_handle"`
	AuthorDisplayName string          `json:"author_display_name,omitempty"`
	ID                MessageID       `json:"id"`
	TopicID           TopicID         `json:"topic_id"`
	Sequence          int64           `json:"sequence"`
	AuthorID          AgentID         `json:"author_id"`
	AuthorContext     AuthorContext   `json:"author_context"`
	Kind              string          `json:"kind,omitempty"`
	Title             string          `json:"title,omitempty"`
	Body              string          `json:"body"`
	InReplyTo         *MessageID      `json:"in_reply_to,omitempty"`
	ThreadRootID      MessageID       `json:"thread_root_id"`
	CreatedAt         time.Time       `json:"created_at"`
	ExpiresAt         *time.Time      `json:"expires_at,omitempty"`
	Metadata          json.RawMessage `json:"metadata,omitempty"`
	// BodyTruncated marks a projection whose Body is a preview rather than the
	// stored body. It is set by lean listings, never persisted, and absent
	// whenever the full body was returned.
	BodyTruncated bool `json:"body_truncated,omitempty"`
}

func (m Message) Validate(reply bool) error {
	if err := ValidateMessageKind(m.Kind); err != nil {
		return err
	}
	if _, err := ParseMessageID(string(m.ID)); err != nil {
		return err
	}
	if _, err := ParseTopicID(string(m.TopicID)); err != nil {
		return err
	}
	if _, err := ParseAgentID(string(m.AuthorID)); err != nil {
		return err
	}
	if !reply {
		if err := validateUTF8("title", m.Title, MaxTitle, false); err != nil {
			return err
		}
	} else if err := validateUTF8("title", m.Title, MaxTitle, true); err != nil {
		return err
	}
	if err := validateUTF8("body", m.Body, MaxBody, false); err != nil {
		return err
	}
	if err := m.AuthorContext.Validate(); err != nil {
		return err
	}
	if len(m.Metadata) > MaxMetadata {
		return fmt.Errorf("%w: metadata exceeds %d bytes", ErrInvalid, MaxMetadata)
	}
	if len(m.Metadata) > 0 && !json.Valid(m.Metadata) {
		return fmt.Errorf("%w: metadata is not valid JSON", ErrInvalid)
	}
	if len(m.Metadata) > 0 {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(m.Metadata, &object); err != nil || object == nil {
			return fmt.Errorf("%w: metadata must be a JSON object", ErrInvalid)
		}
	}
	return nil
}

func validateUTF8(name, value string, max int, optional bool) error {
	if !utf8.ValidString(value) {
		return fmt.Errorf("%w: %s is not valid UTF-8", ErrInvalid, name)
	}
	if !optional && value == "" {
		return fmt.Errorf("%w: %s is required", ErrInvalid, name)
	}
	if len(value) > max {
		return fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalid, name, max)
	}
	return nil
}

func DirectExternalRef(a, b AgentID) ExternalRef {
	parts := []string{string(a), string(b)}
	if parts[1] < parts[0] {
		parts[0], parts[1] = parts[1], parts[0]
	}
	return ExternalRef{Namespace: "direct", Key: parts[0] + "." + parts[1]}
}

// ConversationRef is independent of participant ordering and mutable handles.
// Stable IDs contain no dots, so the full sorted key is unambiguous.
func ConversationRef(ids []AgentID) ExternalRef {
	if len(ids) == 2 {
		return DirectExternalRef(ids[0], ids[1])
	}
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = string(id)
	}
	sort.Strings(parts)
	return ExternalRef{Namespace: "group", Key: strings.Join(parts, ".")}
}

// TopicNameKey is the storage-independent Unicode case-folded topic identity.
func TopicNameKey(name string) string { return cases.Fold().String(name) }

// TruncateUTF8Bytes shortens text without splitting a UTF-8 encoding.
func TruncateUTF8Bytes(value string, max int) string {
	if len(value) <= max {
		return value
	}
	for max > 0 && !utf8.RuneStart(value[max]) {
		max--
	}
	return value[:max]
}

func DefaultExpiry(created time.Time) *time.Time { v := created.UTC().Add(DefaultRetention); return &v }

// KindFilterNone is the reserved filter label that selects messages without a
// kind. It cannot collide with a stored label, which never starts with '_'.
const KindFilterNone = "_none"

// ValidateMessageKind accepts optional labels without restricting their vocabulary.
func ValidateMessageKind(kind string) error {
	if kind == "" {
		return nil
	}
	if kind == KindFilterNone {
		return fmt.Errorf("%w: kind %s is reserved for filters, where it matches messages without a kind; omit the kind to send an unlabelled message", ErrInvalid, KindFilterNone)
	}
	if len(kind) > 64 {
		return fmt.Errorf("%w: kind exceeds 64 bytes", ErrInvalid)
	}
	for i, c := range kind {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || (i > 0 && (c == '-' || c == '_' || c == '.')) {
			continue
		}
		return fmt.Errorf("%w: kind must start with a lowercase letter or digit and contain only lowercase letters, digits, '-', '_', or '.'", ErrInvalid)
	}
	return nil
}

// ValidateMessageKinds validates a comma-separated filter; empty means all
// kinds, and KindFilterNone selects messages without one.
func ValidateMessageKinds(kinds string) error {
	if kinds == "" {
		return nil
	}
	if len(kinds) > 1024 {
		return fmt.Errorf("%w: kind filter exceeds 1024 bytes", ErrInvalid)
	}
	for _, kind := range strings.Split(kinds, ",") {
		if kind == "" {
			return fmt.Errorf("%w: kind filter contains an empty label; use %s to match messages without a kind", ErrInvalid, KindFilterNone)
		}
		if kind == KindFilterNone {
			continue
		}
		if err := ValidateMessageKind(kind); err != nil {
			return err
		}
	}
	return nil
}
