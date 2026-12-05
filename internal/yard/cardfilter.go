package yard

import (
	"slices"

	"yardr-tg/internal/config"
)

// Matches reports whether this card belongs to a bridge with filter f.
func (c Card) Matches(f config.CardFilter) bool {
	topic := c.Topic
	if topic == "" {
		topic = c.Depot // move and preview cards carry their depot here
	}
	if f.CardsDepots != nil || f.CardsAskers != nil {
		return slices.Contains(f.CardsDepots, topic) || slices.Contains(f.CardsAskers, c.Asker)
	}
	return !slices.Contains(f.CardsExcludeDepots, topic) && !slices.Contains(f.CardsExcludeAskers, c.Asker)
}
