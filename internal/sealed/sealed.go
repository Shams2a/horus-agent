// Package sealed ouvre les réglages chiffrés dans le navigateur d'un admin
// pour un seul agent (docs/protocole.md § 6 ter). Network les transmet sans
// pouvoir les lire.
package sealed

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
)

const (
	keyInfo     = "horus-agent config key v1"
	messageInfo = "horus-agent config v1"

	publicKeySize = 65
	nonceSize     = 12
	// Une adresse et une clé API tiennent largement dedans.
	maxSealed = 8 << 10
)

// ErrUnreadable : message abîmé, ou chiffré pour un autre agent.
var ErrUnreadable = errors.New("réglage chiffré illisible")

// DeriveKey tire la clé de déchiffrement (ECDH P-256, disponible dans tous les
// navigateurs) de la clé d'identité de l'agent : pas de second secret à
// stocker, et elle change avec l'identité.
func DeriveKey(identity ed25519.PrivateKey) (*ecdh.PrivateKey, error) {
	for i := range 8 {
		raw, err := hkdf.Key(sha256.New, identity.Seed(), nil, fmt.Sprintf("%s/%d", keyInfo, i), 32)
		if err != nil {
			return nil, err
		}
		// Refusé seulement si le tirage dépasse l'ordre de la courbe (1 sur 2^32).
		if key, err := ecdh.P256().NewPrivateKey(raw); err == nil {
			return key, nil
		}
	}
	return nil, errors.New("clé de configuration impossible à calculer")
}

// PublicKeyBase64 : la forme publiée dans la fiche de la machine.
func PublicKeyBase64(key *ecdh.PrivateKey) string {
	return base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
}

// Open déchiffre base64(clé publique éphémère ‖ nonce ‖ AES-256-GCM).
// L'identifiant de l'agent est authentifié avec le message.
func Open(key *ecdh.PrivateKey, agentID, message string) ([]byte, error) {
	if len(message) > maxSealed {
		return nil, ErrUnreadable
	}
	raw, err := base64.StdEncoding.DecodeString(message)
	if err != nil || len(raw) < publicKeySize+nonceSize {
		return nil, ErrUnreadable
	}
	ephemeral, err := ecdh.P256().NewPublicKey(raw[:publicKeySize])
	if err != nil {
		return nil, ErrUnreadable
	}
	shared, err := key.ECDH(ephemeral)
	if err != nil {
		return nil, ErrUnreadable
	}
	salt := slices.Concat(ephemeral.Bytes(), key.PublicKey().Bytes())
	secret, err := hkdf.Key(sha256.New, shared, salt, messageInfo, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(secret)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	rest := raw[publicKeySize:]
	plain, err := gcm.Open(nil, rest[:nonceSize], rest[nonceSize:], []byte(agentID))
	if err != nil {
		return nil, ErrUnreadable
	}
	return plain, nil
}
