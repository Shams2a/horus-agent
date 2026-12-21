package agent

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Shams2a/horus-agent/internal/config"
	"github.com/Shams2a/horus-agent/internal/protocol"
)

type fakeKuma struct {
	n   int
	err error
}

func (f *fakeKuma) Sample(context.Context) (protocol.Sample, error) {
	f.n++
	return protocol.Sample{
		Target:  protocol.Target{Kind: protocol.TargetUptimeKuma},
		TS:      time.Unix(int64(f.n), 0).UTC(),
		Metrics: protocol.Metrics{UptimeKuma: &protocol.UptimeKuma{Monitors: []protocol.Monitor{}}},
	}, f.err
}

func kumaSamples(req protocol.ReportRequest) (out []protocol.Sample) {
	for _, s := range req.Samples {
		if s.Target.Kind == protocol.TargetUptimeKuma {
			out = append(out, s)
		}
	}
	return out
}

func TestOnlyLatestKumaReadingIsSent(t *testing.T) {
	r, net := newRunner(t, nil)
	r.Kuma = &fakeKuma{err: errors.New("panne")}
	r.Config.UptimeKuma = &config.UptimeKuma{URL: "http://kuma", APIKey: "secret"}
	r.init()
	for range 3 {
		r.collect(context.Background())
	}
	if err := r.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := r.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	first := kumaSamples(net.reports[0])
	if len(net.reports[0].Samples) != 4 || len(first) != 1 || first[0].TS.Unix() != 3 {
		t.Errorf("premier envoi = %+v", net.reports[0].Samples)
	}
	if got := net.reports[0].Facts.Integrations; len(got) != 1 || got[0] != "uptime_kuma" {
		t.Errorf("intégrations = %v", got)
	}
	if len(net.reports[1].Samples) != 0 {
		t.Errorf("la lecture ne doit partir qu'une fois : %+v", net.reports[1].Samples)
	}
}

// Un refus dû aux sondes ne fait perdre ni les mesures, ni la fiche, ni le signal de vie.
func TestRefusedKumaReadingIsDropped(t *testing.T) {
	for _, buffered := range []int{0, 2} {
		r, net := newRunner(t, func(_ int, req protocol.ReportRequest) (int, string) {
			if len(kumaSamples(req)) > 0 {
				return http.StatusRequestEntityTooLarge, `{"error":{"code":"payload_too_large","message":""}}`
			}
			return http.StatusOK, `{"report_interval_s":30}`
		})
		r.Kuma = &fakeKuma{}
		r.init()
		for range buffered {
			r.collect(context.Background())
		}
		r.collectKuma(context.Background())
		if err := r.Flush(context.Background()); err != nil {
			t.Fatal(err)
		}
		last := net.reports[len(net.reports)-1]
		if len(net.reports) != 2 || len(last.Samples) != buffered || last.Facts == nil || r.kuma != nil {
			t.Errorf("%d mesures : %d envois, dernier = %+v", buffered, len(net.reports), last)
		}
	}
}

func TestKumaCountsInReportLimit(t *testing.T) {
	r, net := newRunner(t, nil)
	r.Kuma = &fakeKuma{}
	r.init()
	for range protocol.MaxSamplesPerReport {
		r.collect(context.Background())
	}
	if err := r.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(net.reports) != 2 || len(net.reports[0].Samples) != protocol.MaxSamplesPerReport {
		t.Errorf("%d envois, %d mesures dans le premier", len(net.reports), len(net.reports[0].Samples))
	}
}
