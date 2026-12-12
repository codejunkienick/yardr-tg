package cards

import (
	"time"

	"yardr-tg/internal/yard"
)

// The cards as yardr's Cards answers them, one of each kind, with the
// actions yardr computes for an operator (store/cards.go askActions).

func numbered(c yard.Card) []yard.CardOption {
	var out []yard.CardOption
	for i, o := range c.Options {
		out = append(out, yard.CardOption{Number: i + 1, Label: o.Label, Consequence: o.Consequence, Recommended: c.Recommend == i+1})
	}
	return out
}

var (
	deferSpec   = yard.CardActionSpec{Action: "defer", Label: "Put aside"}
	declineSpec = yard.CardActionSpec{Action: "decline", Label: "Decline", RequiresWords: true}
	takeSpec    = yard.CardActionSpec{Action: "take_back", Label: "Take back", RequiresWords: true}
)

func askCard() yard.Card {
	c := yard.Card{ID: "ask:yt-1:3", Kind: "ask", State: "open", Turn: 2, Bead: "yt-1", BeadTitle: "Pick a db",
		Ask: 3, To: "operator", Asker: "yardmaster", Since: t0.Add(time.Minute), Title: "Which database?",
		Summary: "We need one store.", Context: []string{"We need one store.", "SQLite is <simple> & local."},
		Options:   []yard.AskOption{{Label: "SQLite", Consequence: "one file"}, {Label: "Postgres", Consequence: "a server"}},
		Recommend: 1, Why: "fewer moving parts"}
	c.Actions = []yard.CardActionSpec{{Action: "pick", Label: "Pick", Options: numbered(c)}, deferSpec, declineSpec, takeSpec}
	return c
}

func stageAskCard() yard.Card {
	c := yard.Card{ID: "ask:yt-2:1", Kind: "stage_ask", State: "open", Turn: 1, Bead: "yt-2", Ask: 1,
		Since: t0.Add(time.Minute), Title: "Ship it?", Options: []yard.AskOption{{Label: "Yes"}, {Label: "No"}}}
	c.Actions = []yard.CardActionSpec{{Action: "pick", Label: "Pick", Options: numbered(c)}, deferSpec, declineSpec}
	return c
}

func runCard() yard.Card {
	return yard.Card{ID: "ask:yt-3:7", Kind: "run", State: "open", Turn: 4, Bead: "yt-3", Ask: 7,
		Since: t0.Add(time.Minute), Title: "Run the depot test", Summary: "yardr depot test yt",
		Weight:  []yard.AskWeight{{Class: "code", Line: "runs a program the yard keeps"}},
		Weighty: true, Strong: true,
		Actions: []yard.CardActionSpec{{Action: "approve", Label: "Approve", RequiresWeighed: true, OperatorOnly: true}, deferSpec, declineSpec}}
}

func routineRunCard() yard.Card {
	return yard.Card{ID: "ask:yt-9:2", Kind: "run", State: "open", Turn: 1, Bead: "yt-9", Ask: 2,
		Since: t0.Add(time.Minute), Title: "Nudge the builder", Summary: "yardr session nudge b",
		Actions: []yard.CardActionSpec{{Action: "approve", Label: "Approve"}, deferSpec, declineSpec}}
}

func setupCard() yard.Card {
	fields := []yard.CardField{{Name: "host"}, {Name: "API_KEY", Concealed: true}}
	return yard.Card{ID: "ask:yt-4:2", Kind: "setup", State: "open", Turn: 1, Bead: "yt-4", Ask: 2,
		Since: t0.Add(time.Minute), Title: "Set up the pack mail", Summary: "set up the pack mail", Fields: fields,
		Setup:   &yard.SetupAsked{Pack: "mail", AccountFile: "/home/operator/.secrets/mail.env"},
		Actions: []yard.CardActionSpec{{Action: "approve_setup", Label: "Approve setup", Fields: fields, OperatorOnly: true}, deferSpec, declineSpec}}
}

func secretCard() yard.Card {
	fields := []yard.CardField{{Name: "GITHUB_TOKEN", Concealed: true}}
	return yard.Card{ID: "ask:yt-5:1", Kind: "secret", State: "open", Turn: 1, Bead: "yt-5", Ask: 1,
		Since: t0.Add(time.Minute), Title: "A token for GitHub", Summary: "give GITHUB_TOKEN for github", Fields: fields,
		Secret:  &yard.SecretAsked{Source: "github", Env: []string{"GITHUB_TOKEN"}, Line: "give GITHUB_TOKEN for github"},
		Actions: []yard.CardActionSpec{{Action: "give_secret", Label: "Give", Fields: fields}, deferSpec, {Action: "decline", Label: "Decline"}}}
}

func depotPushCard() yard.Card {
	return yard.Card{ID: "ask:yt-6:1", Kind: "depot_push", State: "open", Turn: 1, Bead: "yt-6", Ask: 1,
		Since: t0.Add(time.Minute), Title: "Push the depot yt", Summary: "turn push on for the depot yt",
		Weight: []yard.AskWeight{{Class: "outside", Line: "pushes to origin"}}, Weighty: true,
		Actions: []yard.CardActionSpec{{Action: "approve", Label: "Approve", RequiresWeighed: true, OperatorOnly: true}, deferSpec, declineSpec}}
}

func identityCard() yard.Card {
	held := 2
	c := yard.Card{ID: "ask:yard:9", Kind: "identity", State: "open", Turn: 1, Held: &held, Bead: "yard", Ask: 9,
		Since: t0.Add(time.Minute), Title: "Who is @kim?", Summary: "who is @kim in telegram",
		Options: []yard.AskOption{{Label: "operator"}, {Label: "nobody"}}}
	c.Actions = []yard.CardActionSpec{{Action: "pick", Label: "Pick", Options: numbered(c), OperatorOnly: true},
		{Action: "defer", Label: "Put aside", OperatorOnly: true}, {Action: "decline", Label: "Decline", RequiresWords: true, OperatorOnly: true}}
	return c
}

func pairingCard() yard.Card {
	return yard.Card{ID: "ask:yt-7:1", Kind: "pairing", State: "open", Turn: 1, Bead: "yt-7", Ask: 1,
		Since: t0.Add(time.Minute), Title: "Pair this yard with far? Type the last three digits",
		Context: []string{"The check is six digits. This card shows you the first three, 482."},
		Weight:  []yard.AskWeight{{Class: "trust", Line: "typing the digits saves the yard as a peer"}},
		Weighty: true, Strong: true,
		Actions: []yard.CardActionSpec{{Action: "words", Label: "Answer", RequiresWords: true}, deferSpec, declineSpec}}
}

func moveCard() yard.Card {
	moves := []yard.Move{{Kind: "outcome", Label: "Done", Outcome: "done", To: "review"},
		{Kind: "stage", Label: "Back to plan", To: "plan", NoteRequired: true}}
	return yard.Card{ID: "move:yt-8", Kind: "move", State: "open", Revision: "r5", Bead: "yt-8", BeadTitle: "Fix it",
		Stage: "decide", Since: t0.Add(time.Minute), Title: "Fix it", Summary: "waits in decide for people", Moves: moves,
		Actions: []yard.CardActionSpec{{Action: "move", Label: "Move", Moves: moves}}}
}

func previewCard() yard.Card {
	return yard.Card{ID: "preview:site", Kind: "preview", State: "open", Revision: "rev-1", Since: t0.Add(time.Minute), Title: "site",
		Summary: "npm run dev", App: &yard.Preview{App: "site", Command: "npm run dev", Port: 5173},
		Actions: []yard.CardActionSpec{{Action: "approve_preview", Label: "Approve preview", OperatorOnly: true},
			{Action: "refuse_preview", Label: "Refuse preview", OperatorOnly: true}}}
}

func allKinds() []yard.Card {
	return []yard.Card{askCard(), stageAskCard(), runCard(), setupCard(), secretCard(), depotPushCard(),
		identityCard(), pairingCard(), moveCard(), previewCard()}
}
