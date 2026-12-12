package yard

import (
	"encoding/json"
	"time"
)

// The card read models, field for field as yardr's store answers them
// (internal/store/cards.go, cards_act.go). Leaves the bridge only passes on
// are kept as json.RawMessage.

// Card states and kinds.
const (
	CardOpen    = "open"
	CardDecided = "decided"
	CardAll     = "all"

	CardKindAsk     = "ask"
	CardKindMove    = "move"
	CardKindPreview = "preview"
)

// AskI18n is the optional structured localization key and parameters carried on
// a yard-authored ask or option alongside its English fallback text.
type AskI18n struct {
	I18nKey    string         `json:"i18n_key,omitempty"`
	I18nParams map[string]any `json:"i18n_params,omitempty"`
}

// Card is one thing waiting on a person: an ask, a parked bead, a preview.
type Card struct {
	AskI18n
	Default    []int      `json:"default,omitempty"`
	DefaultAt  *time.Time `json:"default_at,omitempty"`
	ByDefault  bool       `json:"by_default,omitempty"`
	AnsweredAt *time.Time `json:"answered_at,omitempty"`
	// ID names the card for GetCard: ask:<bead>:<seq>, move:<bead> or
	// preview:<app>.
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	State string `json:"state"`
	// Turn is an ask's turn, Held a mapping card's held count, Revision a
	// parked bead's: what a guarded ActCard names.
	Turn     int    `json:"turn"`
	Held     *int   `json:"held,omitempty"`
	Revision string `json:"revision,omitempty"`

	Bead      string    `json:"bead,omitempty"`
	BeadTitle string    `json:"bead_title,omitempty"`
	Topic     string    `json:"topic,omitempty"`
	Stage     string    `json:"stage,omitempty"`
	Ask       uint64    `json:"ask,omitempty"`
	To        string    `json:"to,omitempty"`
	Asker     string    `json:"asker,omitempty"`
	Since     time.Time `json:"since"`
	Title     string    `json:"title"`
	Summary   string    `json:"summary,omitempty"`
	Context   []string  `json:"context,omitempty"`
	Body      string    `json:"body,omitempty"`

	Weight  []AskWeight `json:"weight,omitempty"`
	Weighty bool        `json:"weighty,omitempty"`
	Strong  bool        `json:"strong,omitempty"`
	Fields  []CardField `json:"fields,omitempty"`

	Options   []AskOption     `json:"options,omitempty"`
	Recommend int             `json:"recommend,omitempty"`
	Why       string          `json:"why,omitempty"`
	About     []AboutBead     `json:"about,omitempty"`
	Secret    *SecretAsked    `json:"secret,omitempty"`
	Concealed *bool           `json:"concealed,omitempty"`
	Run       *RunAsked       `json:"run,omitempty"`
	Ran       *AskRan         `json:"ran,omitempty"`
	Setup     *SetupAsked     `json:"setup,omitempty"`
	DepotPush *DepotPushAsked `json:"depot_push,omitempty"`
	Identity  *IdentityAsked  `json:"identity,omitempty"`
	Decision  *CardDecision   `json:"decision,omitempty"`

	Moves         []Move   `json:"moves,omitempty"`
	Group         string   `json:"group,omitempty"`
	Depot         string   `json:"depot,omitempty"`
	FlowError     string   `json:"flow_error,omitempty"`
	TemplateError string   `json:"template_error,omitempty"`
	App           *Preview `json:"app,omitempty"`

	Actions []CardActionSpec `json:"actions"`
	Preview *CardPreview     `json:"preview,omitempty"`
	// Transport "local_only" says no chat client may act on the card: it is
	// answered at the terminal or in Footplate. Not yet sent by the yard.
	Transport string `json:"transport,omitempty"`
}

// TransportLocalOnly is a card answered at the terminal or in Footplate.
const TransportLocalOnly = "local_only"

// CardField is one input a card's approval takes.
type CardField struct {
	Name      string `json:"name"`
	Concealed bool   `json:"concealed,omitempty"`
	Optional  bool   `json:"optional,omitempty"`
}

// CardOption is one option of a pick, numbered as the write names it.
type CardOption struct {
	Number      int    `json:"number"`
	Label       string `json:"label"`
	Consequence string `json:"consequence"`
	Kind        string `json:"kind,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
	AskI18n
}

// CardActionSpec is one thing the caller may do with a card.
type CardActionSpec struct {
	Action          string       `json:"action"`
	Label           string       `json:"label"`
	RequiresWeighed bool         `json:"requires_weighed,omitempty"`
	RequiresWords   bool         `json:"requires_words,omitempty"`
	OperatorOnly    bool         `json:"operator_only,omitempty"`
	Fields          []CardField  `json:"fields,omitempty"`
	Options         []CardOption `json:"options,omitempty"`
	Moves           []Move       `json:"moves,omitempty"`
}

// CardDecision is what was done with an ask that is not open.
type CardDecision struct {
	Default     []int      `json:"default,omitempty"`
	DefaultAt   *time.Time `json:"default_at,omitempty"`
	ByDefault   bool       `json:"by_default,omitempty"`
	AnsweredAt  *time.Time `json:"answered_at,omitempty"`
	Option      int        `json:"option,omitempty"`
	OptionLabel string     `json:"option_label,omitempty"`
	Words       string     `json:"words,omitempty"`
	By          string     `json:"by,omitempty"`
	ReturnAt    *time.Time `json:"return_at,omitempty"`
	PicksBefore int        `json:"picks_before,omitempty"`
	Given       []string   `json:"given,omitempty"`
	Delivered   []uint64   `json:"delivered,omitempty"`
}

// CardPreview is a card rendered as Markdown by the yard.
type CardPreview struct {
	Title    string `json:"title"`
	Filename string `json:"filename"`
	Markdown string `json:"markdown"`
}

// CardAction is one write on a card (ActCard's req).
type CardAction struct {
	ID       string            `json:"id"`
	Action   string            `json:"action"`
	Turn     *int              `json:"turn,omitempty"`
	Held     *int              `json:"held,omitempty"`
	Revision string            `json:"revision,omitempty"`
	Option   int               `json:"option,omitempty"`
	Words    string            `json:"words,omitempty"`
	Values   map[string]string `json:"values,omitempty"`
	Account  string            `json:"account,omitempty"`
	Host     string            `json:"host,omitempty"`
	Site     string            `json:"site,omitempty"`
	Outcome  string            `json:"outcome,omitempty"`
	To       string            `json:"to,omitempty"`
	Note     string            `json:"note,omitempty"`
	Weighed  bool              `json:"weighed,omitempty"`
	// IdempotencyKey names one action: a retry with the same key and the
	// same action is answered what the first was (Replayed).
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

// CardActionResult is what ActCard did.
type CardActionResult struct {
	ID           string            `json:"id"`
	Action       string            `json:"action"`
	State        string            `json:"state"`
	Turn         int               `json:"turn"`
	CarryPending bool              `json:"carry_pending,omitempty"`
	Approved     *AskApproved      `json:"approved,omitempty"`
	Setup        *AskSetupApproved `json:"setup,omitempty"`
	Keyed        json.RawMessage   `json:"keyed,omitempty"`
	Moved        *MovedBead        `json:"moved,omitempty"`
	Preview      *Preview          `json:"preview,omitempty"`
	Replayed     bool              `json:"replayed,omitempty"`
}

// AskWeight is one line of why a card is weighty.
type AskWeight struct {
	Class string `json:"class"`
	Line  string `json:"line"`
}

// AskOption is one option of an ask.
type AskOption struct {
	Label       string `json:"label"`
	Consequence string `json:"consequence"`
	Kind        string `json:"kind,omitempty"`
	AskI18n
}

// AboutBead is a bead an ask is about.
type AboutBead struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Stage string `json:"stage"`
}

// SecretAsked is a secret ask's request.
type SecretAsked struct {
	Source     string   `json:"source"`
	Env        []string `json:"env"`
	User       string   `json:"user,omitempty"`
	Crew       string   `json:"crew,omitempty"`
	As         string   `json:"as,omitempty"`
	Login      string   `json:"login,omitempty"`
	Hook       string   `json:"hook,omitempty"`
	Harness    string   `json:"harness,omitempty"`
	Google     string   `json:"google,omitempty"`
	Scopes     []string `json:"scopes,omitempty"`
	LoginRun   []string `json:"login_run,omitempty"`
	LoginPaste string   `json:"login_paste,omitempty"`
	Reach      []string `json:"reach,omitempty"`
	Line       string   `json:"line"`
}

// RunAsked is a run ask's command.
type RunAsked struct {
	Argv        []string        `json:"argv"`
	General     []string        `json:"general,omitempty"`
	Command     string          `json:"command"`
	Description string          `json:"description,omitempty"`
	Does        []string        `json:"does"`
	Back        string          `json:"back"`
	BackBy      string          `json:"back_by,omitempty"`
	Carried     json.RawMessage `json:"carried,omitempty"`
	Pack        json.RawMessage `json:"pack,omitempty"`
	Ask         []string        `json:"ask,omitempty"`
}

// AskRan is what an approved run ask ran.
type AskRan struct {
	Argv          []string `json:"argv"`
	Result        string   `json:"result"`
	PendingReason string   `json:"pending_reason,omitempty"`
	Failed        bool     `json:"failed,omitempty"`
}

// SetupAsked is a setup ask's pack, account and presets.
type SetupAsked struct {
	Pack         string          `json:"pack"`
	Label        string          `json:"label,omitempty"`
	Account      []string        `json:"account"`
	AccountFile  string          `json:"account_file,omitempty"`
	Given        bool            `json:"given,omitempty"`
	Missing      []string        `json:"missing,omitempty"`
	Candidates   json.RawMessage `json:"candidates,omitempty"`
	Does         []string        `json:"does"`
	Back         string          `json:"back"`
	BackBy       string          `json:"back_by,omitempty"`
	Carried      json.RawMessage `json:"carried,omitempty"`
	Presets      json.RawMessage `json:"presets"`
	To           json.RawMessage `json:"to"`
	Base         string          `json:"base,omitempty"`
	HostTemplate string          `json:"host_template,omitempty"`
	SiteTemplate string          `json:"site_template,omitempty"`
}

// DepotPushAsked is a depot-push ask.
type DepotPushAsked struct {
	Depot  string   `json:"depot"`
	Off    bool     `json:"off,omitempty"`
	Does   []string `json:"does"`
	Back   string   `json:"back"`
	BackBy string   `json:"back_by,omitempty"`
}

// IdentityAsked is a mapping ask: a sender no user maps.
type IdentityAsked struct {
	Source  string `json:"source"`
	Sender  string `json:"sender"`
	Channel string `json:"channel,omitempty"`
	Held    int    `json:"held,omitempty"`
}

// RecentDefault reports whether a default answer still falls within the change window.
func RecentDefault(byDefault bool, answeredAt *time.Time, now time.Time) bool {
	return byDefault && answeredAt != nil && !answeredAt.After(now) && now.Sub(*answeredAt) <= 72*time.Hour
}

// WaitingBead is one row in the actor's queue of parked beads.
type WaitingBead struct {
	Bead     string    `json:"bead"`
	Title    string    `json:"title"`
	Depot    string    `json:"depot,omitempty"`
	Stage    string    `json:"stage"`
	Since    time.Time `json:"since"`
	Revision string    `json:"revision"`
	Actions  []Move    `json:"actions"`
}

// MoveBeadRequest selects a done outcome or an advance destination.
type MoveBeadRequest struct {
	Bead     string `json:"-"`
	Outcome  string `json:"outcome"`
	To       string `json:"to"`
	Note     string `json:"note"`
	Revision string `json:"revision"`
}

// Link is an external reference attached to a bead.
type Link struct {
	Kind   string `json:"kind"`
	Source string `json:"source"`
	URL    string `json:"url"`
}

// Move is one move a parked bead offers.
type Move struct {
	Kind         string `json:"kind"`
	Label        string `json:"label"`
	Outcome      string `json:"outcome,omitempty"`
	To           string `json:"to"`
	NoteRequired bool   `json:"note_required,omitempty"`
	Terminal     bool   `json:"terminal,omitempty"`
}

// Preview is a preview card's app row.
type Preview struct {
	App           string          `json:"app"`
	Command       string          `json:"command"`
	Dir           string          `json:"dir"`
	Port          int             `json:"port"`
	Depot         string          `json:"depot,omitempty"`
	Commit        string          `json:"commit,omitempty"`
	Dirty         bool            `json:"dirty,omitempty"`
	Kind          string          `json:"kind,omitempty"`
	Bead          string          `json:"bead,omitempty"`
	Stage         string          `json:"stage,omitempty"`
	Through       string          `json:"through,omitempty"`
	Host          string          `json:"host,omitempty"`
	State         string          `json:"state"`
	StateDetail   string          `json:"state_detail,omitempty"`
	Proposer      string          `json:"proposer,omitempty"`
	ProposedAt    time.Time       `json:"proposed_at"`
	Approval      json.RawMessage `json:"approval,omitempty"`
	PID           int             `json:"pid,omitempty"`
	StartedAt     *time.Time      `json:"started_at,omitempty"`
	LastRequestAt *time.Time      `json:"last_request_at,omitempty"`
	RestartCount  int             `json:"restart_count,omitempty"`
	Exits         []time.Time     `json:"exits,omitempty"`
}

// AskApproved is what an approved run ask did.
type AskApproved struct {
	Bead    string          `json:"bead"`
	Ask     uint64          `json:"ask"`
	Asker   string          `json:"asker"`
	Argv    []string        `json:"argv"`
	Does    []string        `json:"does"`
	Result  string          `json:"result"`
	Pairing json.RawMessage `json:"pairing,omitempty"`
}

// AskSetupApproved is what an approved setup ask did.
type AskSetupApproved struct {
	Bead    string   `json:"bead"`
	Ask     uint64   `json:"ask"`
	Asker   string   `json:"asker"`
	Pack    string   `json:"pack"`
	Preset  string   `json:"preset"`
	Given   []string `json:"given,omitempty"`
	Account string   `json:"account,omitempty"`
	Keep    bool     `json:"keep,omitempty"`
	Host    string   `json:"host,omitempty"`
	Site    string   `json:"site,omitempty"`
	Result  string   `json:"result"`
}

// MovedBead is where a move took a bead.
type MovedBead struct {
	Bead   string `json:"bead"`
	Stage  string `json:"stage"`
	Closed bool   `json:"closed,omitempty"`
}
