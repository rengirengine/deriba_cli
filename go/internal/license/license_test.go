package license

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

// vector is a test vector. The server must generate the same key byte for byte.
type vector struct {
	PrivateSeed []byte `json:"private_seed_base64"`
	PublicKey   string `json:"public_key_base64"`
	Payload     string `json:"payload"`
	Key         string `json:"key"`
}

func readVector(t *testing.T) (vector, ed25519.PublicKey) {
	t.Helper()
	content, err := os.ReadFile("testdata/vector.json")
	if err != nil {
		t.Fatal(err)
	}
	var example vector
	err = json.Unmarshal(content, &example)
	if err != nil {
		t.Fatal(err)
	}
	publicKey, isValid := ReadPublicKey(example.PublicKey)
	if !isValid {
		t.Fatalf("%q is not a public key", example.PublicKey)
	}
	return example, publicKey
}

// sign creates a license key like the server.
func (example vector) sign(version string, payload string) string {
	signed := version + "." + base64.RawURLEncoding.EncodeToString([]byte(payload))
	signature := ed25519.Sign(ed25519.NewKeyFromSeed(example.PrivateSeed), []byte(signed))
	return signed + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func TestTheVectorOfTheServer(t *testing.T) {
	example, publicKey := readVector(t)
	if key := example.sign("DRB1", example.Payload); key != example.Key {
		t.Errorf("got the key %s, want %s", key, example.Key)
	}
	license, err := Parse(example.Key, publicKey)
	if err != nil || license.Email != "anna@example.com" {
		t.Errorf("got %+v and the error %v", license, err)
	}
}

func TestKeys(t *testing.T) {
	example, publicKey := readVector(t)
	valid := example.Key
	middle := len(valid) / 3
	stranger := vector{PrivateSeed: make([]byte, ed25519.SeedSize)}
	tests := map[string]struct {
		key  string
		want error
	}{
		"a key that an e-mail program broke": {" " + valid[:middle] + "\r\n" + valid[middle:] + "\n", nil},
		"a field of a later version":         {example.sign("DRB1", `{"email":"a@example.com","kind":"personal","seats":3}`), nil},
		"a kind of a later version":          {example.sign("DRB1", `{"email":"a@example.com","kind":"family"}`), ErrNewer},
		"a later format":                     {example.sign("DRB2", example.Payload), ErrNewer},
		"another payload":                    {strings.Replace(valid, ".eyJ", ".eyK", 1), ErrInvalid},
		"a key without its end":              {valid[:len(valid)-4], ErrInvalid},
		"a key without its signature":        {valid[:strings.LastIndex(valid, ".")], ErrInvalid},
		"a signature of somebody else":       {stranger.sign("DRB1", example.Payload), ErrInvalid},
		"a payload that is no JSON":          {example.sign("DRB1", "anna@example.com"), ErrInvalid},
		"another text":                       {"anna@example.com", ErrInvalid},
		"nothing":                            {"", ErrInvalid},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			license, err := Parse(test.key, publicKey)
			if !errors.Is(err, test.want) {
				t.Errorf("got the error %v, want %v", err, test.want)
			}
			if (err == nil) != (license.Email != "") {
				t.Errorf("got the license %+v with the error %v", license, err)
			}
		})
	}
}

func TestABuildWithoutAPublicKey(t *testing.T) {
	for _, text := range []string{"", "no Base64", "c2hvcnQ="} {
		if _, isValid := ReadPublicKey(text); isValid {
			t.Errorf("%q counts as a public key", text)
		}
	}
}
