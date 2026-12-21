package agent

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Shams2a/horus-agent/internal/config"
	"github.com/Shams2a/horus-agent/internal/kuma"
	"github.com/Shams2a/horus-agent/internal/protocol"
	"github.com/Shams2a/horus-agent/internal/sealed"
)

// configKey : la clé publiée dans la fiche. Vide si la machine refuse d'être
// réglée depuis Network.
func (r *Runner) configKey() string {
	if r.ConfigKey == nil || !r.Config.AllowRemoteUpdate {
		return ""
	}
	return sealed.PublicKeyBase64(r.ConfigKey)
}

// applyKumaOrder relie ou détache Uptime Kuma à la demande de Network
// (§ 6 ter). Renvoie vrai si la demande vient d'être traitée : le résultat
// doit alors partir sans attendre.
func (r *Runner) applyKumaOrder(ctx context.Context, order *protocol.KumaOrder) bool {
	if order == nil || order.ID == "" || r.configKey() == "" {
		return false
	}
	if order.ID == r.LastKumaResult.ID {
		// Déjà traitée : le résultat n'est pas arrivé, on le renvoie.
		result := r.LastKumaResult
		r.kumaResult = &result
		return false
	}
	code := r.kumaOrder(ctx, order)
	if code == "" {
		r.Log.Info("Uptime Kuma réglé depuis Network", "relié", r.Config.UptimeKuma != nil)
	} else {
		r.Log.Warn("réglage d'Uptime Kuma refusé, rien n'est changé", "raison", code)
	}
	r.LastKumaResult = protocol.KumaResult{ID: order.ID, Error: code}
	result := r.LastKumaResult
	r.kumaResult = &result
	return true
}

func (r *Runner) kumaOrder(ctx context.Context, order *protocol.KumaOrder) (code string) {
	var next *config.UptimeKuma
	var reader *kuma.Reader
	if !order.Remove {
		plain, err := sealed.Open(r.ConfigKey, r.Client.AgentID, order.Sealed)
		if err != nil {
			return protocol.KumaUnreadable
		}
		next = &config.UptimeKuma{}
		if err := json.Unmarshal(plain, next); err != nil || next.APIKey == "" {
			return protocol.KumaUnreadable
		}
		if next.URL, err = kuma.NormalizeURL(next.URL); err != nil {
			return protocol.KumaInvalidURL
		}
		// Comme la commande locale : rien n'est enregistré sans une lecture réussie.
		reader = kuma.New(next.URL, next.APIKey)
		if _, err := reader.Read(ctx); err != nil {
			var kerr *kuma.Error
			if errors.As(err, &kerr) {
				return kerr.Code
			}
			return protocol.KumaUnreachable
		}
	}
	if err := config.SaveRemoteKuma(r.KumaStatePath, &config.RemoteKuma{
		AgentID: r.Client.AgentID, OrderID: order.ID, UptimeKuma: next,
	}); err != nil {
		r.Log.Error("réglage d'Uptime Kuma impossible à enregistrer", "erreur", err)
		return protocol.KumaSaveFailed
	}
	r.Config.UptimeKuma = next
	r.Kuma, r.kuma, r.kumaError = nil, nil, ""
	if reader != nil {
		r.Kuma = reader
		r.collectKuma(ctx)
	}
	return ""
}
