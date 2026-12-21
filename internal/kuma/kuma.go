// Package kuma lit les sondes d'un Uptime Kuma du réseau local par son point
// d'accès /metrics (docs/protocole.md § 6 bis). Uptime Kuma n'a pas d'API REST
// officielle : /metrics, protégé par une clé API, est la seule source stable.
package kuma

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Shams2a/horus-agent/internal/protocol"
)

const (
	timeout = 10 * time.Second
	// maxReply borne la lecture de /metrics.
	maxReply = 8 << 20
	// MaxMonitors borne un envoi, pour rester loin de la limite de 1 Mio.
	MaxMonitors = 500
	maxText     = 255
)

// Error est un échec de lecture, avec le code envoyé à Network.
type Error struct {
	Code string
	Err  error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

// Reader interroge un Uptime Kuma. La clé API ne sert qu'à cette lecture :
// elle n'est ni journalisée ni envoyée à Network.
type Reader struct {
	url    string
	apiKey string
	http   *http.Client
}

// NormalizeURL vérifie l'adresse d'Uptime Kuma et la ramène à sa forme de
// base : « /metrics » final, paramètres et barre finale retirés.
func NormalizeURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", errors.New("adresse d'Uptime Kuma invalide, attendu par exemple http://192.168.1.10:3001")
	}
	if u.User != nil {
		return "", errors.New("n'indiquez pas d'identifiants dans l'adresse : la clé API est demandée à part")
	}
	path := strings.TrimRight(strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/metrics"), "/")
	return u.Scheme + "://" + u.Host + path, nil
}

func New(baseURL, apiKey string) *Reader {
	return &Reader{
		url:    strings.TrimRight(baseURL, "/") + "/metrics",
		apiKey: apiKey,
		http: &http.Client{
			Timeout: timeout,
			// Une redirection emmènerait la clé vers une adresse que
			// l'administrateur n'a pas choisie.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// Sample lit les sondes et les présente comme une mesure. Un échec est une
// mesure aussi : Network doit distinguer « Kuma injoignable » de « agent muet ».
func (r *Reader) Sample(ctx context.Context) (protocol.Sample, error) {
	s := protocol.Sample{Target: protocol.Target{Kind: protocol.TargetUptimeKuma}, TS: time.Now().UTC().Truncate(time.Second)}
	monitors, err := r.Read(ctx)
	if err != nil {
		code := protocol.KumaUnreachable
		var kerr *Error
		if errors.As(err, &kerr) {
			code = kerr.Code
		}
		s.Metrics.UptimeKuma = &protocol.UptimeKuma{Error: code}
		return s, err
	}
	s.Metrics.UptimeKuma = &protocol.UptimeKuma{Monitors: monitors}
	return s, nil
}

// Read renvoie les sondes actives, triées par nom. Kuma retire de /metrics
// celles qui sont en pause.
func (r *Reader) Read(ctx context.Context) ([]protocol.Monitor, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return nil, &Error{protocol.KumaUnreachable, err}
	}
	// Kuma attend la clé dans le mot de passe, sans nom d'utilisateur.
	req.SetBasicAuth("", r.apiKey)
	resp, err := r.http.Do(req)
	if err != nil {
		return nil, &Error{protocol.KumaUnreachable, err}
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, &Error{protocol.KumaUnauthorized, errors.New("Uptime Kuma refuse la clé API (inconnue, expirée ou désactivée)")}
	case resp.StatusCode != http.StatusOK:
		return nil, &Error{protocol.KumaInvalidResponse, fmt.Errorf("Uptime Kuma a répondu %d à %s", resp.StatusCode, r.url)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	if err != nil {
		return nil, &Error{protocol.KumaUnreachable, err}
	}
	if len(body) > maxReply {
		return nil, &Error{protocol.KumaInvalidResponse, errors.New("réponse de /metrics trop volumineuse")}
	}
	monitors, known := parse(string(body))
	if !known {
		return nil, &Error{protocol.KumaInvalidResponse, fmt.Errorf("%s ne ressemble pas aux métriques d'Uptime Kuma", r.url)}
	}
	return monitors, nil
}

var statuses = map[float64]string{
	0: protocol.MonitorDown,
	1: protocol.MonitorUp,
	2: protocol.MonitorPending,
	3: protocol.MonitorMaintenance,
}

// parse extrait les sondes. known=false si le texte ne vient pas d'Uptime
// Kuma. Un Kuma sans aucune sonde déclare quand même « # TYPE monitor_status ».
func parse(text string) (monitors []protocol.Monitor, known bool) {
	byKey := map[string]*protocol.Monitor{}
	scanner := bufio.NewScanner(strings.NewReader(text))
	scanner.Buffer(make([]byte, 0, 64<<10), maxReply+1)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "# TYPE monitor_status ") {
			known = true
		}
		if !strings.HasPrefix(line, "monitor_") {
			continue
		}
		name, labels, value, ok := parseLine(line)
		if !ok {
			continue
		}
		switch name {
		case "monitor_status", "monitor_response_time", "monitor_cert_days_remaining", "monitor_cert_is_valid":
		default:
			continue
		}
		key := monitorKey(labels)
		m := byKey[key]
		if m == nil {
			m = &protocol.Monitor{Key: key, Name: clip(labels["monitor_name"]), Type: clip(label(labels, "monitor_type")), Target: clip(target(labels))}
			byKey[key] = m
		}
		switch name {
		case "monitor_status":
			known = true
			m.Status = statuses[value]
		case "monitor_response_time":
			// -1 : la sonde n'a pas de temps de réponse.
			if value >= 0 {
				ms := math.Round(value)
				m.ResponseMS = &ms
			}
		case "monitor_cert_days_remaining":
			days := int(value)
			m.CertDays = &days
		case "monitor_cert_is_valid":
			valid := value == 1
			m.CertValid = &valid
		}
	}
	monitors = []protocol.Monitor{}
	for _, m := range byKey {
		// Sans état lisible, la sonde n'a encore rien mesuré.
		if m.Status != "" {
			monitors = append(monitors, *m)
		}
	}
	sort.Slice(monitors, func(i, j int) bool {
		a, b := monitors[i], monitors[j]
		return a.Name < b.Name || a.Name == b.Name && a.Key < b.Key
	})
	if len(monitors) > MaxMonitors {
		monitors = monitors[:MaxMonitors]
	}
	return monitors, known
}

// parseLine lit « nom{label="valeur",…} valeur » (format texte Prometheus).
func parseLine(line string) (name string, labels map[string]string, value float64, ok bool) {
	open := strings.IndexByte(line, '{')
	if open < 0 {
		return "", nil, 0, false
	}
	name, rest := line[:open], line[open+1:]
	labels = map[string]string{}
	for {
		rest = strings.TrimLeft(rest, ", ")
		if strings.HasPrefix(rest, "}") {
			rest = rest[1:]
			break
		}
		eq := strings.Index(rest, `="`)
		if eq < 0 {
			return "", nil, 0, false
		}
		key := rest[:eq]
		var b strings.Builder
		i, closed := eq+2, false
		for ; i < len(rest); i++ {
			c := rest[i]
			if c == '"' {
				closed = true
				i++
				break
			}
			if c == '\\' && i+1 < len(rest) {
				i++
				if c = rest[i]; c == 'n' {
					c = '\n'
				}
			}
			b.WriteByte(c)
		}
		if !closed {
			return "", nil, 0, false
		}
		labels[key] = b.String()
		rest = rest[i:]
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "", nil, 0, false
	}
	value, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return "", nil, 0, false
	}
	return name, labels, value, true
}

// label : Kuma écrit « null » pour un champ vide.
func label(labels map[string]string, name string) string {
	if v := labels[name]; v != "null" && v != "undefined" {
		return v
	}
	return ""
}

// monitorKey identifie une sonde d'un envoi à l'autre : son identifiant avec
// Kuma 2, une empreinte de sa définition avec Kuma 1, qui ne le donne pas.
func monitorKey(labels map[string]string) string {
	if id := label(labels, "monitor_id"); id != "" && len(id) <= 32 {
		return "id:" + id
	}
	h := sha256.New()
	for _, name := range []string{"monitor_name", "monitor_type", "monitor_url", "monitor_hostname", "monitor_port"} {
		fmt.Fprintf(h, "%q\n", labels[name])
	}
	return "h:" + hex.EncodeToString(h.Sum(nil))[:32]
}

// target : ce que la sonde vérifie, réduit au protocole, à l'hôte et au port.
// Le chemin, les paramètres et les identifiants d'une adresse peuvent contenir
// des secrets : ils restent sur la machine.
func target(labels map[string]string) string {
	host := label(labels, "monitor_hostname")
	port := label(labels, "monitor_port")
	switch label(labels, "monitor_type") {
	case "http", "keyword", "json-query", "real-browser", "grpc-keyword":
	default:
		if host != "" {
			if port != "" && port != "0" {
				return net.JoinHostPort(host, port)
			}
			return host
		}
	}
	u, err := url.Parse(label(labels, "monitor_url"))
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func clip(s string) string {
	s = strings.ToValidUTF8(s, "")
	if r := []rune(s); len(r) > maxText {
		return string(r[:maxText])
	}
	return s
}
