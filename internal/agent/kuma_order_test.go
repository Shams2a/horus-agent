package agent

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Shams2a/horus-agent/internal/config"
	"github.com/Shams2a/horus-agent/internal/protocol"
	"github.com/Shams2a/horus-agent/internal/sealed"
)

// seal fait ce que fait le navigateur (§ 6 ter).
func seal(t *testing.T, to *ecdh.PublicKey, agentID string, value any) string {
	t.Helper()
	plain, _ := json.Marshal(value)
	eph, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	shared, _ := eph.ECDH(to)
	pub := eph.PublicKey().Bytes()
	secret, _ := hkdf.Key(sha256.New, shared, slices.Concat(pub, to.Bytes()), "horus-agent config v1", 32)
	block, _ := aes.NewCipher(secret)
	gcm, _ := cipher.NewGCM(block)
	nonce := make([]byte, gcm.NonceSize())
	return base64.StdEncoding.EncodeToString(slices.Concat(pub, nonce, gcm.Seal(nil, nonce, plain, []byte(agentID))))
}

func fakeKumaServer(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, key, _ := r.BasicAuth(); key != "bonne" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte("# HELP monitor_status Monitor Status\n# TYPE monitor_status gauge\n" +
			`monitor_status{monitor_id="1",monitor_name="Site",monitor_type="http",monitor_url="https://a.fr",monitor_hostname="null",monitor_port="null"} 1` + "\n"))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// orderRunner répond toujours la même demande, tant que l'agent n'a pas rendu compte.
func orderRunner(t *testing.T, order func(r *Runner) protocol.KumaOrder) (*Runner, *fakeNetwork) {
	var r *Runner
	r, net := newRunner(t, func(_ int, req protocol.ReportRequest) (int, string) {
		if req.UptimeKumaResult != nil {
			return http.StatusOK, `{"report_interval_s":30}`
		}
		raw, _ := json.Marshal(map[string]any{"report_interval_s": 30, "uptime_kuma": order(r)})
		return http.StatusOK, string(raw)
	})
	key, err := sealed.DeriveKey(r.Client.Key)
	if err != nil {
		t.Fatal(err)
	}
	r.ConfigKey = key
	r.KumaStatePath = filepath.Join(t.TempDir(), "uptime_kuma.json")
	return r, net
}

func TestKumaOrderIsAppliedSavedAndReported(t *testing.T) {
	url := fakeKumaServer(t)
	r, net := orderRunner(t, func(r *Runner) protocol.KumaOrder {
		return protocol.KumaOrder{ID: "o1", Sealed: seal(t, r.ConfigKey.PublicKey(), "agent-1", map[string]string{"url": url + "/metrics", "api_key": "bonne"})}
	})
	if err := r.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(net.reports) != 2 || net.reports[0].Facts.ConfigKey == "" {
		t.Fatalf("envois = %+v", net.reports)
	}
	last := net.reports[1]
	if last.UptimeKumaResult == nil || *last.UptimeKumaResult != (protocol.KumaResult{ID: "o1"}) {
		t.Errorf("résultat = %+v", last.UptimeKumaResult)
	}
	if last.Facts == nil || len(last.Facts.Integrations) != 1 || len(kumaSamples(last)) != 1 {
		t.Errorf("la fiche et les sondes doivent partir avec le résultat : %+v", last)
	}
	info, err := os.Stat(r.KumaStatePath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("fichier : %v, %v", info, err)
	}
	remote, err := config.LoadRemoteKuma(r.KumaStatePath, "agent-1")
	if err != nil || remote.OrderID != "o1" || *remote.UptimeKuma != (config.UptimeKuma{URL: url, APIKey: "bonne"}) {
		t.Errorf("enregistré = %+v, %v", remote, err)
	}
	if other, err := config.LoadRemoteKuma(r.KumaStatePath, "agent-2"); other != nil || err != nil {
		t.Errorf("réglage d'un autre agent repris : %+v, %v", other, err)
	}
}

func TestKumaOrderFailureChangesNothing(t *testing.T) {
	url := fakeKumaServer(t)
	current := &config.UptimeKuma{URL: "http://actuel", APIKey: "x"}
	for want, value := range map[string]any{
		protocol.KumaUnauthorized: map[string]string{"url": url, "api_key": "mauvaise"},
		protocol.KumaUnreachable:  map[string]string{"url": "http://127.0.0.1:1", "api_key": "bonne"},
		protocol.KumaInvalidURL:   map[string]string{"url": "file:///etc/passwd", "api_key": "bonne"},
		protocol.KumaUnreadable:   "autre chose",
	} {
		r, net := orderRunner(t, func(r *Runner) protocol.KumaOrder {
			return protocol.KumaOrder{ID: "o1", Sealed: seal(t, r.ConfigKey.PublicKey(), "agent-1", value)}
		})
		r.Config.UptimeKuma = current
		if err := r.Flush(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := net.reports[len(net.reports)-1].UptimeKumaResult; got == nil || got.Error != want {
			t.Errorf("%s : résultat = %+v", want, got)
		}
		if _, err := os.Stat(r.KumaStatePath); err == nil || r.Config.UptimeKuma != current {
			t.Errorf("%s : la configuration a changé", want)
		}
	}
}

func TestKumaOrderRemoves(t *testing.T) {
	r, net := orderRunner(t, func(*Runner) protocol.KumaOrder { return protocol.KumaOrder{ID: "o2", Remove: true} })
	r.Config.UptimeKuma = &config.UptimeKuma{URL: "http://kuma", APIKey: "x"}
	r.Kuma = &fakeKuma{}
	if err := r.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.Kuma != nil || len(net.reports[1].Facts.Integrations) != 0 {
		t.Errorf("toujours relié : %+v", net.reports[1])
	}
	// Au redémarrage, le détachement l'emporte sur config.json.
	remote, err := config.LoadRemoteKuma(r.KumaStatePath, "agent-1")
	if err != nil || remote == nil || remote.UptimeKuma != nil {
		t.Errorf("enregistré = %+v, %v", remote, err)
	}
}

// La même demande revient tant que Network n'a pas reçu le résultat.
func TestKumaOrderRunsOnce(t *testing.T) {
	r, net := orderRunner(t, func(*Runner) protocol.KumaOrder { return protocol.KumaOrder{ID: "o1", Remove: true} })
	r.LastKumaResult = protocol.KumaResult{ID: "o1"}
	for range 2 {
		if err := r.Flush(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(net.reports) != 2 || net.reports[1].UptimeKumaResult == nil {
		t.Errorf("envois = %+v", net.reports)
	}
	if _, err := os.Stat(r.KumaStatePath); err == nil {
		t.Error("demande appliquée une deuxième fois")
	}
}

func TestKumaOrderIgnoredWhenRemoteControlIsRefused(t *testing.T) {
	r, net := orderRunner(t, func(*Runner) protocol.KumaOrder { return protocol.KumaOrder{ID: "o1", Remove: true} })
	r.Config.AllowRemoteUpdate = false
	r.Config.UptimeKuma = &config.UptimeKuma{URL: "http://kuma"}
	if err := r.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(net.reports) != 1 || net.reports[0].Facts.ConfigKey != "" || r.Config.UptimeKuma == nil {
		t.Errorf("demande suivie malgré le refus : %+v", net.reports)
	}
}
