// Sign makes the file that tells the Mac app about a new build.
//
//	sign newkey                                    prints a private key, then its public key
//	sign manifest VERSION BUILD MINOS URL APP.zip  prints the signed file; the private key is read from standard input
package main

import (
	"bufio"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
)

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "sign:", err)
		os.Exit(1)
	}
}

func main() {
	b64 := base64.StdEncoding.EncodeToString
	switch {
	case len(os.Args) == 2 && os.Args[1] == "newkey":
		pub, priv, err := ed25519.GenerateKey(nil)
		check(err)
		fmt.Println(b64(priv.Seed()))
		fmt.Println(b64(pub))
	case len(os.Args) == 7 && os.Args[1] == "manifest":
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(line))
		check(err)
		if len(seed) != ed25519.SeedSize {
			check(fmt.Errorf("no private key on standard input"))
		}
		priv := ed25519.NewKeyFromSeed(seed)
		build, err := strconv.Atoi(os.Args[3])
		check(err)
		zip, err := os.ReadFile(os.Args[6])
		check(err)
		sum := sha256.Sum256(zip)
		p, err := json.Marshal(map[string]any{"version": os.Args[2], "build": build, "minOS": os.Args[4], "url": os.Args[5],
			"size": len(zip), "sha256": hex.EncodeToString(sum[:])})
		check(err)
		out, err := json.Marshal(map[string][]byte{"payload": p, "sig": ed25519.Sign(priv, p)})
		check(err)
		fmt.Println(string(out))
		fmt.Fprintln(os.Stderr, "public", b64(priv.Public().(ed25519.PublicKey)))
	default:
		check(fmt.Errorf("say newkey or manifest; see the top of installer/mac/sign/main.go"))
	}
}
