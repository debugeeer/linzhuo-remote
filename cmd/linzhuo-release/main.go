// linzhuo-release generates and signs release manifests. Keep the private key
// outside any public checkout and never copy it to a download server.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
)

var releaseVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

type manifest struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	Notes   string `json:"notes,omitempty"`
}

type envelope struct {
	Manifest  json.RawMessage `json:"manifest"`
	Signature []byte          `json:"signature"`
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: linzhuo-release keygen|public-key|sign|inspect-lan|serve-lan -key <private-key.pem>")
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	keyFile := flags.String("key", "", "path to the private signing key")
	switch args[0] {
	case "keygen", "public-key":
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *keyFile == "" || flags.NArg() != 0 {
			return errors.New("specify -key <private-key.pem>")
		}
		var key ed25519.PrivateKey
		var err error
		if args[0] == "keygen" {
			key, err = generateKey(*keyFile)
		} else {
			key, err = readKey(*keyFile)
		}
		if err != nil {
			return err
		}
		fmt.Println(base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)))
		return nil
	case "sign":
		version := flags.String("version", "", "release version (X.Y.Z)")
		artifact := flags.String("artifact", "", "Windows installer or executable to hash")
		address := flags.String("url", "", "published HTTPS URL of the installer")
		notes := flags.String("notes", "", "optional release notes shown to users")
		notesFile := flags.String("notes-file", "", "optional file containing release notes")
		output := flags.String("out", "", "output manifest JSON file")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *keyFile == "" || *artifact == "" || *output == "" || flags.NArg() != 0 {
			return errors.New("specify -key, -version, -artifact, -url and -out")
		}
		noteText := *notes
		if *notesFile != "" {
			data, err := os.ReadFile(*notesFile)
			if err != nil {
				return err
			}
			noteText = string(data)
		}
		return sign(*keyFile, *version, *artifact, *address, noteText, *output)
	case "inspect-lan":
		return inspectLAN(args[1:])
	case "serve-lan":
		return runServeLAN(args[1:])
	default:
		return fmt.Errorf("unknown release command %q", args[0])
	}
}

func generateKey(path string) (ed25519.PrivateKey, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	err = errors.Join(pem.Encode(file, &pem.Block{Type: "PRIVATE KEY", Bytes: der}), file.Close())
	if err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	return key, nil
}

func readKey(path string) (ed25519.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, errors.New("expected an Ed25519 PKCS#8 key")
	}
	decoded, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := decoded.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("expected an Ed25519 signing key")
	}
	return key, nil
}

func sign(keyFile, version, artifact, address, notes, output string) error {
	if !releaseVersion.MatchString(version) {
		return errors.New("release versions must use X.Y.Z")
	}
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("artifact URL must be a plain HTTPS download URL")
	}
	key, err := readKey(keyFile)
	if err != nil {
		return err
	}
	file, err := os.Open(artifact)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, file)
	if err != nil {
		return err
	}
	if size == 0 {
		return errors.New("refusing to sign an empty executable")
	}
	data, err := json.Marshal(manifest{Version: version, URL: address, SHA256: hex.EncodeToString(hash.Sum(nil)), Size: size, Notes: notes})
	if err != nil {
		return err
	}
	signed, err := json.Marshal(envelope{Manifest: data, Signature: ed25519.Sign(key, data)})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		return err
	}
	return os.WriteFile(output, append(signed, '\n'), 0o644)
}
