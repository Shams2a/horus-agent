package sealed

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"testing"
)

// Vecteur commun avec Network (docs/protocole.md, annexe B). Le message vient
// de frontend/src/lib/sealForAgent.ts.
const (
	vectorSeed    = "9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60"
	vectorAgent   = "384f775e-ab56-4537-a2f6-874d8b559314"
	vectorKey     = "BHlzh0e5MeLuwtGlScEGOB1cxf48zpUa9ZzBx6fOlUv26oUyUXrSRPUhA7JlwXxQfaeu/UWCA7SgPJDGyM0gqZA="
	vectorMessage = "BLdhB6F7NNF7aUGi+9XB1U3Ku+rNOzyXWneW13BwHqngMen8sSce1earcDZsRfELcZEvSVQbANUpna3ZogbhzURn+l2GxcX+0wAiEpPzMuXqOYjzdujJznO5hbFTVWEB97v57zvvWJ57xgRFbaBhCSPKtebNJf/PWApjoXae0ZVt18+aGXIRyZj4kQ5IY1Y/VvVOaEPQpg=="
	vectorPlain   = `{"url":"http://192.168.1.10:3001","api_key":"uk1_exemple"}`
)

func vectorIdentity(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	seed, err := hex.DecodeString(vectorSeed)
	if err != nil {
		t.Fatal(err)
	}
	return ed25519.NewKeyFromSeed(seed)
}

func TestVector(t *testing.T) {
	key, err := DeriveKey(vectorIdentity(t))
	if err != nil {
		t.Fatal(err)
	}
	if got := PublicKeyBase64(key); got != vectorKey {
		t.Fatalf("clé publique = %s", got)
	}
	plain, err := Open(key, vectorAgent, vectorMessage)
	if err != nil || string(plain) != vectorPlain {
		t.Fatalf("message = %q, %v", plain, err)
	}
}

func TestOpenRefusesWhatIsNotForThisAgent(t *testing.T) {
	key, err := DeriveKey(vectorIdentity(t))
	if err != nil {
		t.Fatal(err)
	}
	_, otherIdentity, _ := ed25519.GenerateKey(nil)
	other, err := DeriveKey(otherIdentity)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(other, vectorAgent, vectorMessage); !errors.Is(err, ErrUnreadable) {
		t.Errorf("autre clé : %v", err)
	}
	if _, err := Open(key, "autre-agent", vectorMessage); !errors.Is(err, ErrUnreadable) {
		t.Errorf("autre agent : %v", err)
	}
	raw, _ := base64.StdEncoding.DecodeString(vectorMessage)
	raw[len(raw)-1] ^= 1
	for _, message := range []string{"", "pas du base64", base64.StdEncoding.EncodeToString(raw[:40]), base64.StdEncoding.EncodeToString(raw)} {
		if _, err := Open(key, vectorAgent, message); !errors.Is(err, ErrUnreadable) {
			t.Errorf("%q : %v", message, err)
		}
	}
}
