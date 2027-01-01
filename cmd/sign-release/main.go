package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"strings"

	"roboticus/internal/update"
)

func main() {
	keygen := flag.Bool("keygen", false, "generate a new Ed25519 release signing keypair")
	pubkey := flag.Bool("pubkey", false, "print the hex public key derived from RELEASE_SIGNING_PRIVATE_KEY_HEX")
	filePath := flag.String("file", "", "path to file to sign (e.g. dist/SHA256SUMS.txt)")
	outPath := flag.String("out", "", "path to write detached hex signature (default: <file>.sig)")
	flag.Parse()

	if *keygen {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			fmt.Fprintf(os.Stderr, "generate Ed25519 keypair: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("RELEASE_SIGNING_PRIVATE_KEY_HEX=%s\n", hex.EncodeToString(priv))
		fmt.Printf("RELEASE_SIGNING_PUBLIC_KEY_HEX=%s\n", hex.EncodeToString(pub))
		return
	}

	privHex := strings.TrimSpace(os.Getenv("RELEASE_SIGNING_PRIVATE_KEY_HEX"))
	if *pubkey {
		if privHex == "" {
			fmt.Fprintln(os.Stderr, "RELEASE_SIGNING_PRIVATE_KEY_HEX is empty")
			os.Exit(1)
		}
		pubHex, err := update.PublicKeyHexFromPrivate(privHex)
		if err != nil {
			fmt.Fprintf(os.Stderr, "derive public key: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(pubHex)
		return
	}

	if strings.TrimSpace(*filePath) == "" {
		fmt.Fprintln(os.Stderr, "usage: sign-release (--keygen | --pubkey | --file <path> [--out <sig>])")
		os.Exit(2)
	}
	if privHex == "" {
		fmt.Fprintln(os.Stderr, "RELEASE_SIGNING_PRIVATE_KEY_HEX is required to sign")
		os.Exit(1)
	}
	sigOut := strings.TrimSpace(*outPath)
	if sigOut == "" {
		sigOut = *filePath + ".sig"
	}
	if err := update.SignFile(*filePath, sigOut, privHex); err != nil {
		fmt.Fprintf(os.Stderr, "sign %s: %v\n", *filePath, err)
		os.Exit(1)
	}
	fmt.Printf("signed %s -> %s\n", *filePath, sigOut)
}
