package webhooks

import (
	"net/http"
	"testing"
	"time"
)

// The example from the Standard Webhooks reference libraries, so signing matches other implementations.
func TestSignMatchesTheReferenceVector(t *testing.T) {
	const secret = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
	h, err := Sign(secret, "msg_p5jXN8AQM9LWM0D4loKWxJek", []byte(`{"test": 2432232314}`), time.Unix(1614265330, 0))
	if err != nil {
		t.Fatal(err)
	}
	if got := h.Get("webhook-signature"); got != "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE=" {
		t.Fatalf("signature %s", got)
	}
}

func TestVerify(t *testing.T) {
	secret := NewSecret()
	now := time.Now()
	body := []byte(`{"a":1}`)
	h, _ := Sign(secret, "evt_1", body, now)
	if !Verify(secret, h, body, now, 5*time.Minute) {
		t.Fatal("own signature must verify")
	}
	if Verify(secret, h, []byte(`{"a":2}`), now, 5*time.Minute) {
		t.Fatal("changed body verified")
	}
	if Verify(NewSecret(), h, body, now, 5*time.Minute) {
		t.Fatal("other secret verified")
	}
	if Verify(secret, h, body, now.Add(10*time.Minute), 5*time.Minute) {
		t.Fatal("stale timestamp verified")
	}
	multi := h.Clone()
	multi.Set("webhook-signature", "v1,AAAA "+h.Get("webhook-signature"))
	if !Verify(secret, multi, body, now, 5*time.Minute) {
		t.Fatal("any of several signatures may match")
	}
	if !Verify(secret, http.Header{"Webhook-Id": {"evt_1"}, "Webhook-Timestamp": h["Webhook-Timestamp"], "Webhook-Signature": h["Webhook-Signature"]}, body, now, time.Minute) {
		t.Fatal("canonical header keys must work")
	}
}

func TestKeyRejectsShortAndMalformedSecrets(t *testing.T) {
	for _, s := range []string{"", "secret", "whsec_AAAA", "whsec_!!!"} {
		if _, err := Key(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}
