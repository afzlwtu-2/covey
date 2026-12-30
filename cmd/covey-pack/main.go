// Builds signed Covey offline packages (ID.coveypack in the current folder) with the publisher key from COVEY_ADDON_SEED, and prints the public key builds must trust.
package main

import (
	"covey/internal/addonpack"
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"strings"
)

func main() {
	log.SetFlags(0)
	if len(os.Args) < 2 {
		log.Fatal("covey-pack public | VERSION ID=FILE ... (COVEY_ADDON_SEED: 64 hex digits)")
	}
	seed, err := hex.DecodeString(strings.TrimSpace(os.Getenv("COVEY_ADDON_SEED")))
	if err != nil || len(seed) != ed25519.SeedSize {
		log.Fatal("COVEY_ADDON_SEED must be 64 hex digits (scripts/addon_key.sh)")
	}
	key := ed25519.NewKeyFromSeed(seed)
	for _, arg := range os.Args[2:] {
		id, path, ok := strings.Cut(arg, "=")
		if !ok {
			log.Fatal("expected ID=FILE")
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			log.Fatal(err)
		}
		data, err := addonpack.Sign(id, os.Args[1], os.Getenv("COVEY_ADDON_MIN_CORE"), raw, key)
		if err != nil {
			log.Fatal(err)
		}
		if err = os.WriteFile(id+addonpack.Extension, data, 0644); err != nil {
			log.Fatal(err)
		}
	}
	fmt.Println(hex.EncodeToString(key.Public().(ed25519.PublicKey)))
}
