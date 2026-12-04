package yard

import (
	"encoding/json"
	"time"
)

// The yard's status read models as its store answers them (yardr
// internal/store, internal/limits). Fields the bridge does not read are
// left out and passed over on decode.

// Event is one event of the stream.
type Event struct {
	Seq   uint64    `json:"seq"`
	Kind  string    `json:"kind"`
	Actor string    `json:"actor"`
	At    time.Time `json:"at"`
	// Bead is the bead the event is about, "" when none.
	Bead string `json:"bead,omitempty"`
	// Data is the kind's own fields, absent when there are none.
	Data json.RawMessage `json:"data,omitempty"`
}

// eventWire is an event line as the stream sends it.
type eventWire struct {
	Seq   *uint64         `json:"seq"`
	Kind  string          `json:"kind"`
	Actor string          `json:"actor"`
	At    string          `json:"at"`
	Bead  *string         `json:"bead"`
	Data  json.RawMessage `json:"data"`
}

// User is a user of the yard (GetUser).
type User struct {
	Name       string              `json:"name"`
	Role       string              `json:"role,omitempty"`
	Identities map[string]Identity `json:"identities,omitempty"`
}

// Identity is a user's or crew member's identity on one source.
type Identity struct {
	ID  string `json:"id,omitempty"`
	Key string `json:"key,omitempty"`
}

// Bead is a bead as GetBead and ListBeads answer it.
type Bead struct {
	ID          string         `json:"id"`
	UUID        string         `json:"uuid"`
	Title       string         `json:"title"`
	Body        string         `json:"body,omitempty"`
	Type        string         `json:"type"`
	Stage       string         `json:"stage"`
	Status      string         `json:"status"`
	Priority    int            `json:"priority"`
	Depot       *string        `json:"depot,omitempty"`
	Labels      []string       `json:"labels"`
	Metadata    map[string]any `json:"metadata,omitempty"`
	Hold        bool           `json:"hold,omitempty"`
	Group       *string        `json:"group,omitempty"`
	Session     *string        `json:"session,omitempty"`
	CloseReason *string        `json:"close_reason,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
	ClosedAt    *time.Time     `json:"closed_at,omitempty"`
	CreatedBy   *string        `json:"created_by,omitempty"`
	Originator  string         `json:"originator,omitempty"`
	HeldBy      string         `json:"held_by,omitempty"`
	Rounds      map[string]int `json:"rounds,omitempty"`
	Visited     []string       `json:"visited,omitempty"`
	// Revision is what a guarded write (hold, release, cancel) names.
	Revision string          `json:"revision"`
	Train    string          `json:"train,omitempty"`
	Peer     json.RawMessage `json:"peer,omitempty"`
	Notify   string          `json:"notify,omitempty"`
}

// BeadFilter selects ListBeads' beads. yardr gives it no JSON names: its
// fields go by their Go names.
type BeadFilter struct {
	All            bool       `json:"All,omitempty"`
	Stage          string     `json:"Stage,omitempty"`
	Type           string     `json:"Type,omitempty"`
	Depot          string     `json:"Depot,omitempty"`
	Label          string     `json:"Label,omitempty"`
	Group          string     `json:"Group,omitempty"`
	Knowledge      bool       `json:"Knowledge,omitempty"`
	Train          string     `json:"Train,omitempty"`
	DiscoveredFrom string     `json:"DiscoveredFrom,omitempty"`
	Since          *time.Time `json:"Since,omitempty"`
	Limit          int        `json:"Limit,omitempty"`
	Viewer         string     `json:"Viewer,omitempty"`
}

// Expect guards a bead write: it is refused (ErrConflict) when the bead's
// revision is no longer Revision.
type Expect struct {
	Session  string `json:"session,omitempty"`
	Stage    string `json:"stage,omitempty"`
	Revision string `json:"revision,omitempty"`
}

// BeadView is a bead as a decisions client reads it (Bead).
type BeadView struct {
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	Body    string         `json:"body"`
	Stage   string         `json:"stage"`
	Topic   string         `json:"topic"`
	Labels  []string       `json:"labels"`
	Notes   []BeadNote     `json:"notes"`
	Asks    []BeadAsk      `json:"asks"`
	Rounds  map[string]int `json:"rounds,omitempty"`
	Visited []string       `json:"visited,omitempty"`
	Moves   []BeadMove     `json:"moves,omitempty"`
	Now     *BeadNow       `json:"now,omitempty"`
}

// BeadNote is one note on a bead.
type BeadNote struct {
	Seq    uint64    `json:"seq"`
	Kind   string    `json:"kind"`
	Author string    `json:"author"`
	Text   string    `json:"text"`
	At     time.Time `json:"at"`
	Via    string    `json:"via,omitempty"`
	Files  []BlobRef `json:"files,omitempty"`
}

// BeadAsk is one ask on a bead.
type BeadAsk struct {
	Ask         uint64          `json:"ask"`
	To          string          `json:"to"`
	Asker       string          `json:"asker"`
	Since       time.Time       `json:"since"`
	Question    string          `json:"question"`
	Context     []string        `json:"context"`
	Options     []AskOption     `json:"options"`
	Recommend   int             `json:"recommend,omitempty"`
	Why         string          `json:"why,omitempty"`
	About       []AboutBead     `json:"about,omitempty"`
	State       string          `json:"state"`
	Option      int             `json:"option,omitempty"`
	Words       string          `json:"words,omitempty"`
	By          string          `json:"by,omitempty"`
	ReturnAt    *time.Time      `json:"return_at,omitempty"`
	PicksBefore int             `json:"picks_before,omitempty"`
	Turn        int             `json:"turn"`
	Secret      *SecretAsked    `json:"secret,omitempty"`
	Concealed   *bool           `json:"concealed,omitempty"`
	Given       []string        `json:"given,omitempty"`
	Run         *RunAsked       `json:"run,omitempty"`
	Ran         *AskRan         `json:"ran,omitempty"`
	Setup       *SetupAsked     `json:"setup,omitempty"`
	Identity    *IdentityAsked  `json:"identity,omitempty"`
	Delivered   []uint64        `json:"delivered,omitempty"`
	DepotPush   *DepotPushAsked `json:"depot_push,omitempty"`
	Weight      []AskWeight     `json:"weight,omitempty"`
}

// BeadMove is one move of a bead between stages.
type BeadMove struct {
	From      string    `json:"from"`
	To        string    `json:"to"`
	At        time.Time `json:"at"`
	Outcome   string    `json:"outcome,omitempty"`
	InsteadOf string    `json:"instead_of,omitempty"`
}

// BeadNow is what is happening on a bead.
type BeadNow struct {
	Session *struct {
		Group     string    `json:"group"`
		Kind      string    `json:"kind"`
		Model     string    `json:"model"`
		State     string    `json:"state"`
		StartedAt time.Time `json:"started_at"`
	} `json:"session,omitempty"`
	Activity *struct {
		Kind string    `json:"kind"`
		At   time.Time `json:"at"`
	} `json:"activity,omitempty"`
}

// Session is one agent session on a bead.
type Session struct {
	ID          string         `json:"id"`
	Bead        string         `json:"bead"`
	Group       string         `json:"group"`
	Stage       string         `json:"stage"`
	Runner      string         `json:"runner,omitempty"`
	Kind        string         `json:"kind,omitempty"`
	Model       string         `json:"model,omitempty"`
	Provider    string         `json:"provider,omitempty"`
	State       string         `json:"state"`
	Handle      map[string]any `json:"handle,omitempty"`
	SnoozeUntil *time.Time     `json:"snooze_until,omitempty"`
	Error       *string        `json:"error,omitempty"`
	Stopped     bool           `json:"stopped"`
	StartedAt   time.Time      `json:"started_at"`
	EndedAt     *time.Time     `json:"ended_at,omitempty"`
	Nudge       *NudgeRequest  `json:"nudge,omitempty"`
	Train       string         `json:"train,omitempty"`
	Originator  string         `json:"originator,omitempty"`
	Login       string         `json:"login,omitempty"`
}

// SessionFilter selects ListSessions' sessions; like BeadFilter it goes by
// Go names.
type SessionFilter struct {
	All     bool       `json:"All,omitempty"`
	Bead    string     `json:"Bead,omitempty"`
	Running bool       `json:"Running,omitempty"`
	Since   *time.Time `json:"Since,omitempty"`
	Limit   int        `json:"Limit,omitempty"`
}

// Route sends a stage's beads to a group.
type Route struct {
	ID                  string          `json:"id"`
	Stage               string          `json:"stage"`
	Type                *string         `json:"type,omitempty"`
	Depot               *string         `json:"depot,omitempty"`
	Label               *string         `json:"label,omitempty"`
	AndLabels           []string        `json:"and_labels,omitempty"`
	BeadPriority        *int            `json:"bead_priority,omitempty"`
	Originator          *string         `json:"originator,omitempty"`
	Group               string          `json:"group"`
	Note                string          `json:"note,omitempty"`
	When                string          `json:"when,omitempty"`
	Else                json.RawMessage `json:"else,omitempty"`
	SkipBuilderProvider bool            `json:"skip_builder_provider,omitempty"`
}

// Group is a group of agents that serves stages.
type Group struct {
	Name          string          `json:"name"`
	Runner        string          `json:"runner"`
	Config        map[string]any  `json:"config"`
	Limit         int             `json:"limit"`
	Members       []string        `json:"members,omitempty"`
	Subscriptions json.RawMessage `json:"subscriptions,omitempty"`
	Defined       string          `json:"defined,omitempty"`
}

// CrewMember is a standing agent of the yard, with its session's state.
type CrewMember struct {
	Name           string              `json:"name"`
	Runner         string              `json:"runner"`
	Config         map[string]any      `json:"config"`
	Dir            string              `json:"dir"`
	On             []string            `json:"on"`
	MaxAge         string              `json:"max_age"`
	HandoffGrace   string              `json:"handoff_grace"`
	ContextHandoff string              `json:"context_handoff,omitempty"`
	Enabled        bool                `json:"enabled"`
	Journal        string              `json:"journal"`
	Revision       string              `json:"revision,omitempty"`
	Defined        string              `json:"defined,omitempty"`
	Model          string              `json:"model,omitempty"`
	Kind           string              `json:"kind,omitempty"`
	Identities     map[string]Identity `json:"identities,omitempty"`

	// The session's state (yardr's embedded CrewSession).
	Generation    string         `json:"session_generation,omitempty"`
	ContextModel  *string        `json:"context_model,omitempty"`
	State         string         `json:"state"`
	Status        string         `json:"status,omitempty"`
	Handle        map[string]any `json:"handle,omitempty"`
	StartedAt     *time.Time     `json:"started_at,omitempty"`
	Failures      int            `json:"failures,omitempty"`
	RetryAfter    *time.Time     `json:"retry_after,omitempty"`
	Nudge         *NudgeRequest  `json:"nudge,omitempty"`
	ContextPct    int            `json:"context_pct,omitempty"`
	ContextWindow int            `json:"context_window,omitempty"`
	ContextAt     *time.Time     `json:"context_at,omitempty"`
	Cursor        uint64         `json:"cursor"`
	Notified      uint64         `json:"notified"`

	Launch      *CrewLaunch `json:"launch,omitempty"`
	LoginScreen bool        `json:"login_screen,omitempty"`
	LoginLed    bool        `json:"login_led,omitempty"`

	Conversations json.RawMessage `json:"conversations,omitempty"`
	Switch        *CrewSwitch     `json:"switch,omitempty"`
}

// NudgeRequest is a nudge waiting on, or taken by, a session.
type NudgeRequest struct {
	ID         string     `json:"id"`
	Text       string     `json:"text"`
	Clear      bool       `json:"clear,omitempty"`
	Interrupt  bool       `json:"interrupt,omitempty"`
	By         string     `json:"by"`
	At         time.Time  `json:"at"`
	Ask        uint64     `json:"ask,omitempty"`
	State      string     `json:"state"`
	Boot       string     `json:"boot,omitempty"`
	ClaimedAt  *time.Time `json:"claimed_at,omitempty"`
	Generation string     `json:"session_generation,omitempty"`
}

// Nudge is what NudgeSession sends: Target is a session, bead or crew
// member; User the crew member's user where it runs per user.
type Nudge struct {
	Target    string
	User      string
	Text      string
	Clear     bool
	Interrupt bool
}

// SessionNudge is the nudge NudgeSession recorded, and whom it is for.
type SessionNudge struct {
	NudgeRequest
	Session string `json:"session,omitempty"`
	Bead    string `json:"bead,omitempty"`
	Crew    string `json:"crew,omitempty"`
	User    string `json:"user,omitempty"`
}

// Peer is a linked yard.
type Peer struct {
	Name     string     `json:"name"`
	URL      string     `json:"url,omitempty"`
	Send     []string   `json:"send"`
	Receive  []string   `json:"receive"`
	AddedAt  time.Time  `json:"added_at"`
	Build    string     `json:"build,omitempty"`
	HeardAt  *time.Time `json:"heard_at,omitempty"`
	Away     int        `json:"away"`
	Beads    int        `json:"beads"`
	Waiting  int        `json:"waiting"`
	Failed   int        `json:"failed"`
	Error    string     `json:"error,omitempty"`
	Mails    int        `json:"mails,omitempty"`
	Messages int        `json:"messages,omitempty"`
}

// PeerOut is one message waiting to go to a peer, or failed to.
type PeerOut struct {
	Peer     string          `json:"peer"`
	ID       string          `json:"id"`
	Kind     string          `json:"kind"`
	Re       string          `json:"re,omitempty"`
	Body     json.RawMessage `json:"body"`
	Seq      uint64          `json:"seq,omitempty"`
	At       time.Time       `json:"at"`
	From     string          `json:"from,omitempty"`
	Attempts int             `json:"attempts,omitempty"`
	Error    string          `json:"error,omitempty"`
	RetryAt  *time.Time      `json:"retry_at,omitempty"`
	Failed   *time.Time      `json:"failed,omitempty"`
	Tries    int             `json:"tries,omitempty"`
}

// Mailbox is a user's inbox (UserInbox).
type Mailbox struct {
	Mail   []Letter `json:"mail"`
	Unread int      `json:"unread"`
	Last   uint64   `json:"last"`
	From   []string `json:"from"`
}

// Letter is one mail.
type Letter struct {
	Seq       uint64     `json:"seq"`
	At        time.Time  `json:"at"`
	From      string     `json:"from"`
	Sender    string     `json:"sender,omitempty"`
	To        string     `json:"to"`
	Text      string     `json:"text"`
	Read      bool       `json:"read"`
	Reactions []Reaction `json:"reactions,omitempty"`
	Timer     string     `json:"timer,omitempty"`
	Delivery  string     `json:"delivery,omitempty"`
	As        string     `json:"as,omitempty"`
	Via       string     `json:"via,omitempty"`
	Files     []BlobRef  `json:"files,omitempty"`
	Answered  uint64     `json:"answered,omitempty"`
}

// Reaction is an emoji on a mail.
type Reaction struct {
	From  string `json:"from"`
	Emoji string `json:"emoji"`
}

// BlobRef is a stored file a mail or note carries.
type BlobRef struct {
	Hash     string `json:"hash"`
	Type     string `json:"type"`
	Bytes    int64  `json:"bytes"`
	Name     string `json:"name,omitempty"`
	NotTaken string `json:"not_taken,omitempty"`
}

// BlobFile is a stored file a mail is sent with.
type BlobFile struct {
	Hash string `json:"hash"`
	Name string `json:"name,omitempty"`
}

// RepliedMail is who a reply went to.
type RepliedMail struct {
	To      string `json:"to"`
	ReplyTo uint64 `json:"reply_to"`
}

// Limits is the yard's quota windows (yardr limits --json).
type Limits struct {
	Limits   []ProviderLimits `json:"limits"`
	Sources  []ProviderLimits `json:"sources"`
	Unmapped []string         `json:"unmapped"`
	Head     uint64           `json:"head"`
}

// ProviderLimits is one provider's windows, or one source's that answers
// for itself (Source set, Provider empty); a read of a group or kind names
// the kind asked for instead of the provider.
type ProviderLimits struct {
	Provider string        `json:"provider,omitempty"`
	Kind     string        `json:"kind,omitempty"`
	Source   string        `json:"source,omitempty"`
	Kinds    []string      `json:"kinds,omitempty"`
	BurnedBy []string      `json:"burned_by,omitempty"`
	Limits   *LimitsReport `json:"limits,omitempty"`
	Window   string        `json:"window,omitempty"`
	ResetsAt *time.Time    `json:"resets_at,omitempty"`
	Unknown  string        `json:"limits_unknown,omitempty"`
}

// LimitsReport is what one source answered.
type LimitsReport struct {
	Source   string        `json:"source,omitempty"`
	Provider string        `json:"provider,omitempty"`
	AskedAt  *time.Time    `json:"asked_at,omitempty"`
	Plan     string        `json:"plan,omitempty"`
	Windows  []LimitWindow `json:"windows"`
}

// LimitWindow is one window of a provider's limits.
type LimitWindow struct {
	Label         string     `json:"label"`
	Model         string     `json:"model,omitempty"`
	UsedPercent   *float64   `json:"used_percent,omitempty"`
	TargetPercent *float64   `json:"target_percent,omitempty"`
	ResetsAt      *time.Time `json:"resets_at,omitempty"`
}

// Depot is a repository or directory the yard works in.
type Depot struct {
	Name string `json:"name"`
	Kind string `json:"kind,omitempty"`
	Base string `json:"base,omitempty"`
}

// CrewLaunch is what a crew member's running session was launched with.
type CrewLaunch struct {
	Kind   string `json:"kind,omitempty"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

// CrewSwitchTarget is the pick a crew switch saves: EnvFile nil keeps the
// crew member's, "" removes it.
type CrewSwitchTarget struct {
	Kind    string   `json:"kind"`
	Model   string   `json:"model"`
	Args    []string `json:"args"`
	EnvFile *string  `json:"env_file,omitempty"`
}

// CrewSwitchRequest is RequestCrewSwitch's req; WaitSeconds is 600.
type CrewSwitchRequest struct {
	RequestID         string           `json:"request_id"`
	Crew              string           `json:"crew"`
	Revision          string           `json:"revision"`
	SessionGeneration string           `json:"session_generation"`
	Target            CrewSwitchTarget `json:"target"`
	WaitSeconds       int              `json:"wait_seconds"`
}

// CrewSwitchWait is the handoff wait the yard requires.
const CrewSwitchWait = 600

// CrewSwitchReceipt is a switch request's or force action's durable receipt.
type CrewSwitchReceipt struct {
	RequestID string     `json:"request_id"`
	Existing  bool       `json:"existing"`
	Operation CrewSwitch `json:"operation"`
}

// CrewSwitch is one switch operation.
type CrewSwitch struct {
	ID         string     `json:"id"`
	Generation string     `json:"generation"`
	Crew       string     `json:"crew"`
	Target     CrewLaunch `json:"target"`
	Mode       string     `json:"mode"`
	State      string     `json:"state"`
	Unresolved bool       `json:"unresolved"`
	Deadline   *time.Time `json:"deadline,omitempty"`
}

// FlowsBoard is the flows view (Flows): each depot's flows and stages.
type FlowsBoard struct {
	Depots []FlowsDepot `json:"depots"`
}

// FlowsDepot is one depot of the flows view.
type FlowsDepot struct {
	Name  string      `json:"name"`
	Flows []FlowsFlow `json:"flows"`
}

// FlowsFlow is one flow of a depot, its stages in travel order.
type FlowsFlow struct {
	Name   string       `json:"name"`
	Type   string       `json:"type"`
	Source string       `json:"source"`
	Stages []FlowsStage `json:"stages"`
}

// FlowsStage is one stage and its open beads; Fold is set only where the
// routed group is a siding.
type FlowsStage struct {
	Stage string     `json:"stage"`
	Group string     `json:"group"`
	Fold  *int       `json:"fold,omitempty"`
	Beads []FlowBead `json:"beads"`
}

// FlowBead is one bead of the flows view.
type FlowBead struct {
	Bead  string `json:"bead"`
	Title string `json:"title"`
}

// SidingBead is what a fold makes of one bead: Stuck says why it would
// leave it ("" for a bead it takes).
type SidingBead struct {
	Bead   string `json:"bead"`
	Points int    `json:"points"`
	Stuck  string `json:"stuck,omitempty"`
}

// NextStages is where a bead may move next, in the flow's order.
type NextStages struct {
	Bead   string   `json:"bead"`
	Stage  string   `json:"stage"`
	Stages []string `json:"stages"`
}
