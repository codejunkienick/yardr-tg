package cards

import (
	"strings"
	"testing"

	"yardr-tg/internal/i18n"
	"yardr-tg/internal/tg"
	"yardr-tg/internal/yard"
)

func TestLocalizeCardAndOptions(t *testing.T) {
	en, ru := i18n.MustFor(i18n.English), i18n.MustFor(i18n.Russian)
	type m = map[string]any
	ask := func(k string, p m) yard.AskI18n { return yard.AskI18n{I18nKey: k, I18nParams: p} }

	cases := []struct {
		name              string
		card              yard.Card
		enSub, ruSub, opt []string
	}{
		{
			name: "blocked_pane",
			card: yard.Card{
				Title: "en", Context: []string{"The pane asks: Continue?", "│ 1. Yes", "│ 2. No"},
				AskI18n: ask("ask.crew.blocked_pane", m{"crew": "ym", "asked": "ym", "pane_state": "shown", "pane_question": "Continue?", "waiting_mail_seq": float64(42), "waiting_mail_from": "alice", "waiting_mail_more": float64(2)}),
				Options: []yard.AskOption{
					{Label: "Yes", Consequence: "en", AskI18n: ask("ask.crew.blocked_pane.option.press", m{"key": "1", "crew": "ym"})},
					{Label: "Restart ym", Consequence: "en", AskI18n: ask("ask.crew.blocked_pane.option.restart", m{"asked": "ym", "restart_cmd": "yardr crew restart ym", "handoff_grace": "30s"})},
				},
			},
			enSub: []string{"ym is at a question", "The pane asks: Continue?", "│ 1. Yes", "mail 42 from alice waits unread, and 2 more"},
			ruSub: []string{"ym остановился на вопросе", "Панель спрашивает: Continue?", "│ 1. Yes", "│ 2. No", "письмо 42 от alice ждёт непрочитанным, и ещё 2 от людей"},
			opt:   []string{"Yes|нажимает 1 в панели ym", "Перезапустить ym|запускает новую сессию"},
		},
		{
			name: "login_pick",
			card: yard.Card{
				Title: "en", Why: "en why",
				AskI18n: ask("ask.harness.login_pick", m{"crew": "ym", "who": "ym", "kind": "claude", "label": "Claude", "has_api_key": true}),
				Options: []yard.AskOption{
					{Label: "Codex: ChatGPT", Consequence: "en", AskI18n: ask("ask.harness.login_pick.option.login", m{"label": "Codex", "crew": "ym", "switch_kind": true, "method": "ChatGPT"})},
					{Label: "Claude: API key", Consequence: "en", AskI18n: ask("ask.harness.login_pick.option.api_key", m{"label": "Claude", "crew": "ym", "switch_kind": false})},
				},
			},
			enSub: []string{"ym is not logged in", "An API key choice", "ym already runs Claude"},
			ruSub: []string{"ym не вошёл в аккаунт", "Выбор API-ключа", "ym уже работает на Claude"},
			opt:   []string{"Codex: ChatGPT|переключает ym", "Claude: API-ключ|запрашивает API-ключ"},
		},
		{
			name: "claim.identity+you_decide",
			card: yard.Card{
				Title: "en", Asker: "yard",
				AskI18n: ask("ask.claim.identity", m{"source": "tg", "sender": "bob", "channel": "ops"}),
				Options: []yard.AskOption{
					{Label: "Someone new", Consequence: "en", AskI18n: ask("ask.claim.identity.option.someone_new", nil)},
					{Label: "Let in once", Consequence: "en", AskI18n: ask("ask.claim.identity.option.let_in", m{"sender": "bob", "speaker": "outside"})},
					{Label: "You decide", Consequence: "leave it to yard", Kind: "you_decide"},
				},
			},
			enSub: []string{"from bob in channel ops. Who is this?", "Its sender is bob in channel ops"},
			ruSub: []string{"от bob в канале ops. Кто это?", "Отправитель — bob в канале ops"},
			opt:   []string{"Кто-то новый|напишите имя", "Пустить один раз|outside", "Решайте сами|оставить решение за yard"},
		},
		{
			name:  "pairing.confirm host",
			card:  yard.Card{Title: "en", AskI18n: ask("ask.pairing.confirm", m{"side": "host", "calls": "south", "peer": "south-yard", "key": "pk1", "shown": "123", "word": "amber", "expires": "14:00", "reopen": "yardr peer pair --card --name south-yard"})},
			enSub: []string{"last three digits", "first three, 123", "yardr peer pair --card --name south-yard"},
			ruSub: []string{"последние три цифры", "первые три — 123", "yardr peer pair --card --name south-yard"},
		}, {
			name:  "pairing.confirm call",
			card:  yard.Card{Title: "en", AskI18n: ask("ask.pairing.confirm", m{"side": "call", "calls": "north", "peer": "north-yard", "key": "pk2", "shown": "456", "word": "cedar", "expires": "15:00", "url": "https://north.example"})},
			enSub: []string{"first three digits", "last three, 456", "https://north.example"},
			ruSub: []string{"первые три цифры", "последние три — 456", "https://north.example"},
		}, {
			name:  "daemon.lost",
			card:  yard.Card{Title: "en", AskI18n: ask("ask.daemon.lost", m{"last_alive": "12:00", "recorded_at": "12:05"})},
			enSub: []string{"last alive at 12:00. Start it?", "daemon_lost event at 12:05"},
			ruSub: []string{"последний раз был активен в 12:00. Запустить его?", "потерю демона в 12:05"},
		},
		{
			name: "stage.moves asking",
			card: yard.Card{
				Title: "en", Context: []string{"Bead: b-1 — Fix"}, Why: "en why",
				AskI18n: ask("ask.stage.moves", m{"stage": "decide", "bead": "b-1", "title": "Fix", "asking_stage": "new"}),
				Options: []yard.AskOption{{Label: "new", Consequence: "en", AskI18n: ask("ask.stage.moves.option.answer", m{"destination": "new"})}},
			},
			enSub: []string{"new asks a question before the bead goes on — b-1: Fix", "Bead: b-1 — Fix", "It answers the question new asked"},
			ruSub: []string{"Этап new задаёт вопрос перед продолжением — b-1: Fix", "Bead: b-1 — Fix", "Это ответ на вопрос этапа new"},
			opt:   []string{"new|Ответить: задача вернётся на этап new"},
		},
		{
			name:  "stage.moves custom_question",
			card:  yard.Card{Title: "Custom — b-1: Fix", Context: []string{"Bead: b-1 — Fix"}, AskI18n: ask("ask.stage.moves", m{"stage": "decide", "bead": "b-1", "title": "Fix", "custom_question": "Custom", "failed_stage": "new"})},
			enSub: []string{"Custom — b-1: Fix", "Bead: b-1 — Fix"},
			ruSub: []string{"Custom — b-1: Fix", "Bead: b-1 — Fix"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			enL, ruL := LocalizeCard(en, &tc.card), LocalizeCard(ru, &tc.card)
			enS := strings.Join(append([]string{enL.Title, enL.Why}, enL.Context...), "\n")
			ruS := strings.Join(append([]string{ruL.Title, ruL.Why}, ruL.Context...), "\n")
			for _, sub := range tc.enSub {
				if !strings.Contains(enS, sub) {
					t.Errorf("EN missing %q", sub)
				}
			}
			for _, sub := range tc.ruSub {
				if !strings.Contains(ruS, sub) {
					t.Errorf("RU missing %q", sub)
				}
			}
			if strings.Contains(ruS, "42.0") || strings.Contains(ruS, "e+") {
				t.Errorf("float formatting in RU: %s", ruS)
			}
			for i, want := range tc.opt {
				o := tc.card.Options[i]
				lbl, cons := LocalizeOption(ru, o.AskI18n, o.Kind, tc.card.Asker, o.Label, o.Consequence)
				p := strings.SplitN(want, "|", 2)
				if !strings.Contains(lbl, p[0]) || !strings.Contains(cons, p[1]) {
					t.Errorf("opt[%d] = (%q, %q), want (%q, %q)", i, lbl, cons, p[0], p[1])
				}
			}
		})
	}
}

func TestLocalizeFallbackAndHTMLSafety(t *testing.T) {
	ru := i18n.MustFor(i18n.Russian)
	type m = map[string]any
	for _, tc := range []struct {
		name string
		ai   yard.AskI18n
	}{
		{"unknown key", yard.AskI18n{I18nKey: "ask.future.unknown", I18nParams: m{"x": "1"}}},
		{"missing param", yard.AskI18n{I18nKey: "ask.daemon.lost", I18nParams: m{"last_alive": "12:00"}}},
		{"wrong type", yard.AskI18n{I18nKey: "ask.harness.login_pick", I18nParams: m{"crew": "c", "who": "w", "label": "l", "has_api_key": "yes"}}},
		{"unknown side", yard.AskI18n{I18nKey: "ask.pairing.confirm", I18nParams: m{"side": "other", "calls": "a", "peer": "b", "key": "k", "shown": "123", "word": "w", "expires": "14:00"}}},
	} {
		got := LocalizeCard(ru, &yard.Card{Title: "EN title", Context: []string{"EN ctx"}, AskI18n: tc.ai})
		if got.Title != "EN title" || len(got.Context) != 1 || got.Context[0] != "EN ctx" || strings.Contains(got.Title+got.Context[0], "{") {
			t.Fatalf("%s: got %+v, want exact English fallback", tc.name, got)
		}
	}

	h := newHarness(t, func(o *Options) { o.Lang = i18n.Russian })
	evil := `<script>&"'{crew}`
	h.y.put(yard.Card{
		ID: "ask:b-1:1", Kind: yard.CardKindAsk, State: yard.CardOpen, Turn: 1, Bead: "b-1", Ask: 1, To: "operator", Asker: "yard",
		Title: "EN fallback", Summary: "EN summary", Context: []string{"EN summary"},
		AskI18n: yard.AskI18n{I18nKey: "ask.daemon.lost", I18nParams: m{"last_alive": evil, "recorded_at": "12:05"}},
		Options: []yard.AskOption{{Label: "You decide", Consequence: "leave it to yard", Kind: "you_decide"}},
		Actions: []yard.CardActionSpec{{Action: "pick", Options: []yard.CardOption{{Number: 1, Label: "You decide", Kind: "you_decide"}}}},
	})
	msgID := h.publish("ask:b-1:1")
	sent := h.tgf.Message(msgID).Text
	if _, err := tg.VisibleText(sent); err != nil {
		t.Fatalf("invalid HTML: %v\n%s", err, sent)
	}
	if !strings.Contains(sent, tg.EscapeHTML(evil)) || strings.Contains(sent, "<script>") || strings.Contains(sent, "EN summary") {
		t.Fatalf("HTML not escaped or English summary leaked:\n%s", sent)
	}
	if !strings.Contains(sent, "Решайте сами") || !strings.Contains(h.labels(msgID), "1. Решайте сами") {
		t.Fatalf("you_decide not localized:\n%s\nbuttons: %s", sent, h.labels(msgID))
	}
	if titles, err := h.s.OpenAskTitles(h.ctx(), 5); err != nil || len(titles) != 1 || !strings.Contains(titles[0], "Демон этого ярда") {
		t.Fatalf("OpenAskTitles = %v, %v", titles, err)
	}
	if text, _, err := h.s.decideList(h.ctx(), 0); err != nil || !strings.Contains(text, "Демон этого ярда") {
		t.Fatalf("decideList = %q, %v", text, err)
	}
	h.tap(msgID, "1. Решайте сами")
	if got := h.tgf.Message(msgID).Text; !strings.Contains(got, "Выбрано: 1. Решайте сами") {
		t.Fatalf("decided outcome not localized:\n%s", got)
	}
}
