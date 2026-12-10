// Command minisig checks a release's minisign 2 signature with vmchamp's
// own code (internal/upgrade, the code self upgrade runs), so no
// minisign binary is needed where releases are built:
//
//	minisig verify -m SHA256SUMS -t "vmchamp 1.4.2" [-x SHA256SUMS.minisig2] [-P <public key line>]
//
// The key is the release key compiled in (internal/upgrade's
// releaseKey) unless -P names another (tests); the trusted comment must
// be exactly -t. Exit 0: it verified; 1: it did not (the reason on
// stderr); 2: usage.
//
// For tests only (real releases are signed by the maintainer's
// minisign 2 on their own machine):
//
//	minisig generate -p KEY.pub -s KEY.key     a key without a password
//	minisig sign -s KEY.key -m FILE -t COMMENT writes FILE.minisig2 (or -x)
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/wubbl0rz/VmChamp/internal/minisign"
	"github.com/wubbl0rz/VmChamp/internal/upgrade"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

const usage = `usage: minisig verify -m FILE -t COMMENT [-x SIG] [-P PUBKEY]
       minisig sign -s KEY -m FILE -t COMMENT [-x SIG]     (tests)
       minisig generate -p PUB -s KEY                      (tests)`

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	fs := flag.NewFlagSet("minisig "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("m", "", "the signed file")
	sigPath := fs.String("x", "", "the signature (default FILE.minisig2)")
	comment := fs.String("t", "", "the trusted comment")
	pub := fs.String("P", "", "a public key line instead of the release key (verify; tests)")
	pubOut := fs.String("p", "", "where the public key goes (generate)")
	key := fs.String("s", "", "the secret key (sign, generate)")
	if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	if *sigPath == "" {
		*sigPath = *file + ".minisig2"
	}
	var err error
	switch args[0] {
	case "verify":
		if *file == "" || *comment == "" {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		var id string
		id, err = verify(*file, *sigPath, *comment, *pub)
		if err == nil {
			fmt.Fprintf(stdout, "%s: signed by key %s, trusted comment %q\n", *file, id, *comment)
		}
	case "sign":
		if *file == "" || *key == "" || *comment == "" {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		err = sign(*key, *file, *sigPath, *comment)
	case "generate":
		if *pubOut == "" || *key == "" {
			fmt.Fprintln(stderr, usage)
			return 2
		}
		err = generate(*pubOut, *key)
	default:
		fmt.Fprintln(stderr, usage)
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "minisig: %v\n", err)
		return 1
	}
	return 0
}

// verify checks sig over file with the release key (or pub) and that
// its trusted comment is exactly comment; it returns the key ID.
func verify(file, sigPath, comment, pub string) (string, error) {
	var pk upgrade.PublicKey
	var err error
	if pub != "" {
		pk, err = upgrade.ParsePublicKey(pub)
	} else {
		pk, err = upgrade.Key()
	}
	if err != nil {
		return "", err
	}
	msg, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(sigPath)
	if err != nil {
		return "", err
	}
	sig, err := upgrade.ParseSignature(raw)
	if err != nil {
		return "", fmt.Errorf("%s: %v", sigPath, err)
	}
	got, err := upgrade.Verify(pk, msg, sig)
	if err != nil {
		return "", fmt.Errorf("%s: %v", sigPath, err)
	}
	if got != comment {
		return "", fmt.Errorf("%s: signed for %q, not %q", sigPath, got, comment)
	}
	id := pk.ID
	for i, j := 0, len(id)-1; i < j; i, j = i+1, j-1 {
		id[i], id[j] = id[j], id[i]
	}
	return fmt.Sprintf("%X", id), nil
}

func sign(keyPath, file, sigPath, comment string) error {
	raw, err := os.ReadFile(keyPath)
	if err != nil {
		return err
	}
	k, err := minisign.ParseSecretKey(raw)
	if err != nil {
		return fmt.Errorf("%s: %v", keyPath, err)
	}
	msg, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	sig, err := k.Sign(msg, comment)
	if err != nil {
		return err
	}
	return os.WriteFile(sigPath, sig, 0o644)
}

func generate(pubPath, keyPath string) error {
	if _, err := os.Stat(keyPath); err == nil {
		return errors.New(keyPath + " exists: not overwritten")
	}
	k, err := minisign.Generate()
	if err != nil {
		return err
	}
	sf, err := k.SecretFile()
	if err != nil {
		return err
	}
	pf, err := k.PublicFile()
	if err != nil {
		return err
	}
	if err := os.WriteFile(keyPath, sf, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(pubPath, pf, 0o644); err != nil {
		return err
	}
	return nil
}

// publicLine is the base64 line of a public key file.
func publicLine(pubFile string) string {
	l := strings.Split(strings.TrimSpace(pubFile), "\n")
	return l[len(l)-1]
}
