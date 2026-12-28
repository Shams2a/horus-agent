package agent

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Shams2a/horus-agent/internal/protocol"
)

func sentSoftware(net *fakeNetwork) int {
	n := 0
	for _, r := range net.reports {
		if r.Software != nil {
			n++
		}
	}
	return n
}

func TestSoftwareSentOnceThenDailyIfUnknown(t *testing.T) {
	stored := "null"
	r, net := newRunner(t, func(_ int, req protocol.ReportRequest) (int, string) {
		if req.Software != nil {
			stored = `"` + req.Software.Hash + `"`
		}
		return http.StatusOK, `{"software_hash":` + stored + `}`
	})
	r.Config.Collectors = []string{"system", "software"}
	now := time.Now()
	r.Now = func() time.Time { return now }
	ctx := context.Background()
	for range 3 {
		if err := r.Flush(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := sentSoftware(net); got != 1 {
		t.Fatalf("%d envois de logiciels, attendu 1", got)
	}
	if n := r.Collector.(*fakeCollector).software; n != 1 {
		t.Errorf("%d relevés le même jour, attendu 1", n)
	}
	// Le lendemain : relevé refait, mais identique, donc pas renvoyé.
	now = now.Add(SoftwareInterval)
	r.Flush(ctx)
	if n := r.Collector.(*fakeCollector).software; n != 2 || sentSoftware(net) != 1 {
		t.Errorf("relevés = %d, envois = %d", n, sentSoftware(net))
	}
	// Network a perdu le relevé : il est renvoyé.
	stored = "null"
	r.Flush(ctx)
	if got := sentSoftware(net); got != 2 {
		t.Errorf("%d envois après la perte du relevé, attendu 2", got)
	}
}

func TestSoftwareNotSentToOldNetworkOrWhenUnchecked(t *testing.T) {
	r, net := newRunner(t, nil) // réponse sans software_hash
	r.Config.Collectors = []string{"software"}
	r.Flush(context.Background())
	r2, net2 := newRunner(t, func(int, protocol.ReportRequest) (int, string) {
		return http.StatusOK, `{"software_hash":null}`
	})
	r2.Flush(context.Background())
	if sentSoftware(net)+sentSoftware(net2) != 0 {
		t.Error("logiciels envoyés à tort")
	}
	if r.Collector.(*fakeCollector).software+r2.Collector.(*fakeCollector).software != 0 {
		t.Error("logiciels relevés à tort")
	}
}

func TestSoftwareRefusedIsNotRepeated(t *testing.T) {
	r, net := newRunner(t, func(_ int, req protocol.ReportRequest) (int, string) {
		if req.Software != nil {
			return http.StatusRequestEntityTooLarge, `{"error":{"code":"payload_too_large"}}`
		}
		return http.StatusOK, `{"software_hash":null}`
	})
	r.Config.Collectors = []string{"software"}
	for range 3 {
		if err := r.Flush(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if got := sentSoftware(net); got != 1 {
		t.Errorf("%d envois, attendu 1", got)
	}
}
