package kuma

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Shams2a/horus-agent/internal/protocol"
)

const v2 = `# HELP process_cpu_user_seconds_total Total user CPU time spent in seconds.
process_cpu_user_seconds_total 12.3
# TYPE monitor_cert_days_remaining gauge
monitor_cert_days_remaining{monitor_id="1",monitor_name="Site \"public\", prod",monitor_type="http",monitor_url="https://user:secret@www.example.com/hook/s3cr3t?token=abc",monitor_hostname="null",monitor_port="null"} 41
monitor_cert_is_valid{monitor_id="1",monitor_name="Site \"public\", prod",monitor_type="http",monitor_url="https://user:secret@www.example.com/hook/s3cr3t?token=abc",monitor_hostname="null",monitor_port="null"} 1
# TYPE monitor_uptime_ratio gauge
monitor_uptime_ratio{monitor_id="1",monitor_name="Site \"public\", prod",monitor_type="http",window="1d"} 0.99
# TYPE monitor_response_time gauge
monitor_response_time{monitor_id="1",monitor_name="Site \"public\", prod",monitor_type="http",monitor_url="https://user:secret@www.example.com/hook/s3cr3t?token=abc",monitor_hostname="null",monitor_port="null"} 84.4
monitor_response_time{env="prod",monitor_id="2",monitor_name="Base",monitor_type="port",monitor_url="https://",monitor_hostname="10.0.0.5",monitor_port="5432"} -1
# TYPE monitor_status gauge
monitor_status{monitor_id="1",monitor_name="Site \"public\", prod",monitor_type="http",monitor_url="https://user:secret@www.example.com/hook/s3cr3t?token=abc",monitor_hostname="null",monitor_port="null"} 1
monitor_status{env="prod",monitor_id="2",monitor_name="Base",monitor_type="port",monitor_url="https://",monitor_hostname="10.0.0.5",monitor_port="5432"} 0
monitor_status{monitor_id="3",monitor_name="Tâche",monitor_type="push",monitor_url="https://",monitor_hostname="null",monitor_port="null"} 3
`

func TestParseV2(t *testing.T) {
	monitors, known := parse(v2)
	if !known || len(monitors) != 3 {
		t.Fatalf("known = %v, sondes = %+v", known, monitors)
	}
	db, site, push := monitors[0], monitors[1], monitors[2]
	if db.Key != "id:2" || db.Target != "10.0.0.5:5432" || db.Status != "down" || db.ResponseMS != nil || db.CertDays != nil {
		t.Errorf("base = %+v", db)
	}
	if site.Name != `Site "public", prod` || site.Status != "up" || *site.ResponseMS != 84 || *site.CertDays != 41 || !*site.CertValid {
		t.Errorf("site = %+v", site)
	}
	if push.Status != "maintenance" || push.Target != "" {
		t.Errorf("push = %+v", push)
	}
	raw, _ := json.Marshal(monitors)
	for _, secret := range []string{"secret", "s3cr3t", "token"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("« %s » ne doit pas quitter la machine : %s", secret, raw)
		}
	}
}

func TestParseV1UsesStableFingerprint(t *testing.T) {
	line := `monitor_status{monitor_name="Web",monitor_type="http",monitor_url="http://a",monitor_hostname="null",monitor_port="null"} `
	first, _ := parse(line + "1\n")
	second, _ := parse(line + "0\n")
	other, _ := parse(strings.Replace(line, "http://a", "http://b", 1) + "1\n")
	if !strings.HasPrefix(first[0].Key, "h:") || first[0].Key != second[0].Key || first[0].Key == other[0].Key {
		t.Errorf("clés : %s, %s, %s", first[0].Key, second[0].Key, other[0].Key)
	}
}

func TestParseIgnoresBrokenLines(t *testing.T) {
	monitors, _ := parse("monitor_status{monitor_name=\"a\nmonitor_status{} \nmonitor_status{monitor_id=\"1\"} Nan\nmonitor_status 1\n")
	if len(monitors) != 0 {
		t.Errorf("sondes = %+v", monitors)
	}
}

func TestReadAuthenticatesAndMapsErrors(t *testing.T) {
	status, body := http.StatusOK, v2
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, pass, _ := r.BasicAuth(); r.URL.Path != "/kuma/metrics" || user != "" || pass != "uk1_cle" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if status == http.StatusFound {
			w.Header().Set("Location", "/ailleurs")
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	defer srv.Close()

	good := New(srv.URL+"/kuma", "uk1_cle")
	if s, err := good.Sample(context.Background()); err != nil || len(s.Metrics.UptimeKuma.Monitors) != 3 || s.Target.Kind != "uptime_kuma" {
		t.Fatalf("lecture = %+v, %v", s, err)
	}
	// Un Kuma sans sonde renvoie une liste vide, pas une erreur.
	body = "# TYPE monitor_status gauge\n"
	if s, err := good.Sample(context.Background()); err != nil || s.Metrics.UptimeKuma.Monitors == nil {
		t.Errorf("Kuma vide = %+v, %v", s.Metrics.UptimeKuma, err)
	}
	body = "<html></html>"
	check(t, good, protocol.KumaInvalidResponse)
	status = http.StatusFound
	check(t, good, protocol.KumaInvalidResponse)
	check(t, New(srv.URL+"/kuma", "autre"), protocol.KumaUnauthorized)
	srv.Close()
	check(t, good, protocol.KumaUnreachable)
}

func check(t *testing.T, r *Reader, code string) {
	t.Helper()
	s, err := r.Sample(context.Background())
	var kerr *Error
	if !errors.As(err, &kerr) || s.Metrics.UptimeKuma.Error != code || s.Metrics.UptimeKuma.Monitors != nil {
		t.Errorf("attendu %s, reçu %+v (%v)", code, s.Metrics.UptimeKuma, err)
	}
	if err != nil && strings.Contains(err.Error(), "uk1_cle") {
		t.Error("la clé API ne doit pas apparaître dans l'erreur")
	}
}

func TestNormalizeURL(t *testing.T) {
	for in, want := range map[string]string{
		" http://10.0.0.2:3001/ ":        "http://10.0.0.2:3001",
		"https://kuma.lan/metrics":       "https://kuma.lan",
		"https://lan/kuma/metrics/?a=b#": "https://lan/kuma",
		"10.0.0.2:3001":                  "",
		"ftp://kuma":                     "",
		"http://admin:mdp@kuma":          "",
	} {
		got, err := NormalizeURL(in)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("%q : %q, %v", in, got, err)
		}
	}
}
