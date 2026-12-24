package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Shams2a/horus-agent/internal/config"
	"github.com/Shams2a/horus-agent/internal/kuma"
)

// UptimeKumaOptions de `horus-agent uptime-kuma`.
type UptimeKumaOptions struct {
	URL string
	// KeyFile : fichier qui contient la clé API. Pas d'option pour la clé
	// elle-même : elle resterait dans l'historique du shell et dans ps.
	KeyFile string
	Remove  bool
	Out     io.Writer
}

// UptimeKuma relie l'agent à un Uptime Kuma du réseau local, ou l'en détache.
// La connexion est vérifiée avant d'enregistrer quoi que ce soit.
func UptimeKuma(ctx context.Context, opts UptimeKumaOptions) error {
	if err := requireRoot(); err != nil {
		return err
	}
	cfg, _, err := config.LoadEffective(config.ConfigPath, config.RemoteKumaPath)
	if err != nil {
		return err
	}
	if opts.Remove {
		if cfg.UptimeKuma == nil {
			fmt.Fprintln(opts.Out, "Aucun Uptime Kuma n'est relié à cet agent.")
			return nil
		}
		cfg.UptimeKuma = nil
		if err := saveAndRestart(cfg); err != nil {
			return err
		}
		fmt.Fprintln(opts.Out, "Uptime Kuma détaché, clé API supprimée de cette machine. Network retirera ses sondes au prochain envoi.")
		return nil
	}

	address, key, err := askUptimeKuma(cfg.UptimeKuma, opts)
	if err != nil {
		return err
	}
	monitors, err := kuma.New(address, key).Read(ctx)
	if err != nil {
		return fmt.Errorf("rien n'a été enregistré : %w", err)
	}
	cfg.UptimeKuma = &config.UptimeKuma{URL: address, APIKey: key}
	if err := saveAndRestart(cfg); err != nil {
		return err
	}
	fmt.Fprintf(opts.Out, "Uptime Kuma relié : %d sonde(s) lue(s) sur %s.\n", len(monitors), address)
	fmt.Fprintln(opts.Out, "Si ce n'est pas déjà fait, installez l'intégration Uptime Kuma pour l'organisation depuis la Marketplace de Network : elle vaut dans tous ses projets. Les sondes seront dans le menu Ajouter du canvas.")
	return nil
}

func askUptimeKuma(current *config.UptimeKuma, opts UptimeKumaOptions) (address, key string, err error) {
	address = opts.URL
	if opts.KeyFile != "" {
		raw, err := os.ReadFile(opts.KeyFile)
		if err != nil {
			return "", "", err
		}
		key = strings.TrimSpace(string(raw))
	}
	if address == "" || key == "" {
		p, closeTTY, err := OpenTTY()
		if err != nil {
			return "", "", errors.New("aucun terminal disponible : relancez avec --url et --key-file")
		}
		defer closeTTY()
		if address == "" {
			def := ""
			if current != nil {
				def = current.URL
			}
			if address, err = p.Ask("Adresse d'Uptime Kuma (ex. http://192.168.1.10:3001)", def); err != nil {
				return "", "", err
			}
		}
		if key == "" {
			p.Printf("Créez une clé dans Uptime Kuma : Paramètres > Clés API.\n")
			if key, err = p.Secret("Clé API"); err != nil {
				return "", "", err
			}
		}
	}
	if address, err = kuma.NormalizeURL(address); err != nil {
		return "", "", err
	}
	if key == "" {
		return "", "", errors.New("la clé API est obligatoire")
	}
	return address, key, nil
}

func saveAndRestart(cfg *config.Config) error {
	_, gid, err := agentAccount()
	if err != nil {
		return err
	}
	if err := config.Save(config.ConfigPath, cfg, gid); err != nil {
		return err
	}
	// La commande locale l'emporte sur un réglage reçu de Network.
	if err := config.RemoveRemoteKuma(config.RemoteKumaPath); err != nil {
		return err
	}
	return restartService()
}

// keptUptimeKuma : la configuration Kuma à garder quand on réinstalle en
// reprenant le même agent. Un nouvel agent, peut-être dans une autre
// organisation, repart sans elle.
func keptUptimeKuma(replaceID string) *config.UptimeKuma {
	if replaceID == "" {
		return nil
	}
	old, _, err := config.LoadEffective(config.ConfigPath, config.RemoteKumaPath)
	if err != nil || old.AgentID != replaceID {
		return nil
	}
	return old.UptimeKuma
}
