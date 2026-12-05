package yard

import (
	"testing"

	"yardr-tg/internal/config"
)

// A preview on an included depot whose proposer is not in cards_askers must
// route to the include bridge, like a move card does.
func TestMatchesDepotFallback(t *testing.T) {
	preview := Card{Kind: CardKindPreview, Depot: "render", Asker: "yardmaster"}
	move := Card{Kind: CardKindMove, Depot: "render", Asker: "yardmaster"}
	ask := Card{Kind: CardKindAsk, Topic: "render", Asker: "yardmaster"}
	include := config.CardFilter{CardsDepots: []string{"render"}, CardsAskers: []string{"secretary"}}
	exclude := config.CardFilter{CardsExcludeDepots: []string{"render"}, CardsExcludeAskers: []string{"secretary"}}
	for _, tc := range []struct {
		name   string
		card   Card
		filter config.CardFilter
		want   bool
	}{
		{"preview include", preview, include, true},
		{"move include", move, include, true},
		{"ask include", ask, include, true},
		{"preview exclude", preview, exclude, false},
		{"move exclude", move, exclude, false},
		{"preview open filter", preview, config.CardFilter{}, true},
		{"preview other depot", Card{Kind: CardKindPreview, Depot: "odyssey", Asker: "yardmaster"}, include, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.card.Matches(tc.filter); got != tc.want {
				t.Errorf("Matches = %v, want %v", got, tc.want)
			}
		})
	}
}
