package tg

import "context"

// Poll types.
const (
	PollRegular = "regular"
	PollQuiz    = "quiz"
)

// InputPollOption is one sendPoll option.
type InputPollOption struct {
	Text string `json:"text"`
}

// SendPollParams is sendPoll. IsAnonymous is always sent: the zero value
// asks Telegram for a non-anonymous poll.
type SendPollParams struct {
	ChatID               int64             `json:"chat_id"`
	MessageThreadID      int64             `json:"message_thread_id,omitempty"`
	Question             string            `json:"question"`
	Options              []InputPollOption `json:"options"`
	IsAnonymous          bool              `json:"is_anonymous"`
	Type                 string            `json:"type,omitempty"`
	AllowsMultipleAnswer bool              `json:"allows_multiple_answers,omitempty"`
	CorrectOptionID      *int              `json:"correct_option_id,omitempty"`
	Explanation          string            `json:"explanation,omitempty"`
	OpenPeriod           int               `json:"open_period,omitempty"`
	DisableNotification  bool              `json:"disable_notification,omitempty"`
	MessageEffectID      string            `json:"message_effect_id,omitempty"`
}

// SendPoll sends a native poll.
func (c *Client) SendPoll(ctx context.Context, p SendPollParams) (Message, error) {
	var m Message
	if err := c.post(ctx, "sendPoll", p, &m); err != nil {
		return Message{}, err
	}
	return m, nil
}
