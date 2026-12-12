package store

// Message is one normalized row in the messages table.
type Message struct {
	ChatJID       string
	ID            string
	SenderJID     string
	SenderAlt     string
	FromMe        bool
	TS            int64
	Type          string
	RawType       string
	Body          string
	QuotedID      string
	QuotedSender  string
	MentionedJIDs []string
	IsForwarded   bool
	IsViewOnce    bool
	ExpiresAt     int64
	MediaMime     string
	MediaFilename string
	MediaSize     int64
	MediaStatus   string // "", "pending", "downloaded", "skipped", "failed"
}

type Chat struct {
	JID              string
	Name             string
	Type             string
	Description      string
	CreatedAt        int64
	EphemeralSeconds int64
}

type Contact struct {
	JID          string
	Phone        string
	LID          string
	SavedName    string
	PushName     string
	BusinessName string
	IsMe         bool
}

type Participant struct {
	MemberJID string
	MemberAlt string
	Role      string
}

// BackfillItem is one row of backfill_state.
type BackfillItem struct {
	ChatJID      string
	Status       string
	UntilTS      int64
	OldestTS     int64
	RequestsMade int
}

// Anchor is the oldest stored message of a chat, used to request older history.
type Anchor struct {
	ChatJID   string
	ID        string
	SenderJID string
	FromMe    bool
	TS        int64
}
