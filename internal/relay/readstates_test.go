package relay

import (
	"testing"
	"time"

	"yardr-tg/internal/store"
)

// A step that moved a message on after offer listed it stops the offer.
func TestSendOfferRereadsStateUnderLock(t *testing.T) {
	ctx, now := t.Context(), time.Now()
	st, _ := store.Open(ctx, t.TempDir()+"/s.db")
	defer st.Close()
	listed := store.ReadState{MessageID: 60, ConversationID: "1", Crew: "c", State: store.ReadLanded}
	st.Land(ctx, listed, now)
	st.AdvanceReadState(ctx, 60, store.ReadRead, now)
	(&ReadStates{r: &Relay{st: st}}).sendOffer(ctx, listed, now)
	if _, ok, _ := st.Delivery(ctx, "readstate:offer:60"); ok {
		t.Fatal("stale offer reserved")
	}
}
