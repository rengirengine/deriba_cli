// Package license checks whether the paid features of Deriba are available. The check does not require an
// account or a server.
package license

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

// License is the payload that the server signs after a payment. The license key has the form
// DRB1.PAYLOAD.SIGNATURE. The payload is JSON, and the signature covers everything before the second dot.
type License struct {
	Email string `json:"email"`
	Kind  string `json:"kind"`
}

const (
	version      = "DRB1"
	kindPersonal = "personal"
)

var (
	// ErrInvalid is returned if the server did not sign the key.
	ErrInvalid = errors.New("the license key is not valid. Copy the whole key, which begins with DRB1, from the e-mail")
	// ErrNewer is returned if the license requires a later version of Deriba.
	ErrNewer = errors.New("the license requires a later version of Deriba. Install the latest version, then add the license again")
)

// ReadPublicKey decodes the Base64 public key that is embedded in a build.
func ReadPublicKey(text string) (key ed25519.PublicKey, isValid bool) {
	content, err := base64.StdEncoding.DecodeString(text)
	return content, err == nil && len(content) == ed25519.PublicKeySize
}

// Parse verifies a license key and returns its payload.
func Parse(text string, publicKey ed25519.PublicKey) (License, error) {
	// E-mail programs can break a long key into several lines.
	text = strings.Join(strings.Fields(text), "")
	first, rest, _ := strings.Cut(text, ".")
	if first != version && strings.HasPrefix(first, "DRB") {
		return License{}, ErrNewer
	}
	payload, signature, _ := strings.Cut(rest, ".")
	signatureBytes, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil || !ed25519.Verify(publicKey, []byte(first+"."+payload), signatureBytes) {
		return License{}, ErrInvalid
	}
	content, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return License{}, ErrInvalid
	}
	var license License
	err = json.Unmarshal(content, &license)
	if err != nil {
		return License{}, ErrInvalid
	}
	if license.Kind != kindPersonal {
		return License{}, ErrNewer
	}
	return license, nil
}
