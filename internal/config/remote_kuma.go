package config

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
)

// RemoteKumaPath : réglage Uptime Kuma reçu de Network (§ 6 ter). L'agent ne
// peut pas écrire dans /etc : il le garde dans son dossier, lisible par lui
// seul. Ce fichier l'emporte sur config.json.
const RemoteKumaPath = StateDir + "/uptime_kuma.json"

// RemoteKuma : le dernier réglage appliqué depuis Network.
type RemoteKuma struct {
	// AgentID : un fichier laissé par un autre agent est ignoré.
	AgentID string `json:"agent_id"`
	OrderID string `json:"order_id"`
	// UptimeKuma : nil si Network a demandé de détacher Uptime Kuma.
	UptimeKuma *UptimeKuma `json:"uptime_kuma"`
}

// LoadRemoteKuma renvoie nil si rien n'a été réglé depuis Network pour cet agent.
func LoadRemoteKuma(path, agentID string) (*RemoteKuma, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var remote RemoteKuma
	if err := json.Unmarshal(raw, &remote); err != nil {
		return nil, err
	}
	if remote.AgentID != agentID {
		return nil, nil
	}
	return &remote, nil
}

// SaveRemoteKuma écrit le réglage de façon atomique, en 0600.
func SaveRemoteKuma(path string, remote *RemoteKuma) error {
	raw, err := json.Marshal(remote)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// RemoveRemoteKuma efface le réglage reçu de Network : celui de la machine
// reprend la main.
func RemoveRemoteKuma(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// LoadEffective lit config.json, puis applique le réglage reçu de Network.
// Un réglage reçu illisible n'empêche pas l'agent de tourner.
func LoadEffective(path, remotePath string) (*Config, *RemoteKuma, error) {
	cfg, err := Load(path)
	if err != nil {
		return nil, nil, err
	}
	remote, err := LoadRemoteKuma(remotePath, cfg.AgentID)
	if err != nil || remote == nil {
		return cfg, nil, nil
	}
	cfg.UptimeKuma = remote.UptimeKuma
	return cfg, remote, nil
}
