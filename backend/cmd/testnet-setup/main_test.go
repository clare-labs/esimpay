package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stellar/go-stellar-sdk/keypair"
	"github.com/stellar/go-stellar-sdk/protocols/horizon"

	"github.com/clare-labs/esimpay/backend/internal/testnet"
)

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func load(t *testing.T, path string) []*keypair.Full {
	t.Helper()
	keys, err := loadKeys(path)
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

func TestLoadKeysCreatesThenReuses(t *testing.T) {
	path := filepath.Join(t.TempDir(), envFile)
	first := load(t, path)
	written := read(t, path)
	second := load(t, path)

	for i := range names {
		if first[i].Seed() != second[i].Seed() {
			t.Errorf("%s key changed on second load", names[i])
		}
	}
	if first[0].Seed() == first[1].Seed() {
		t.Error("MERCHANT and USER share a key")
	}
	values := testnet.ParseEnv([]byte(written))
	if _, err := keypair.ParseFull(values["SIGNING_SECRET"]); err != nil {
		t.Error("no valid SIGNING_SECRET")
	}
	if len(values["JWT_SECRET"]) != 64 || values["JWT_SECRET"] == values["SIGNING_SECRET"] {
		t.Error("no 32-byte hex JWT_SECRET")
	}
	if read(t, path) != written {
		t.Error("file rewritten on second load")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestLoadKeysKeepsExistingLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), envFile)
	merchant := keypair.MustRandom()
	// Hand-edited: quoted, exported, an empty entry and no final newline.
	before := "# mine\nexport MERCHANT_SECRET=\"" + merchant.Seed() + "\"\nOTHER=1\nUSER_SECRET="
	if err := os.WriteFile(path, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	keys := load(t, path)
	if keys[0].Seed() != merchant.Seed() {
		t.Error("existing MERCHANT key not reused")
	}
	if got, want := read(t, path), before+"\nUSER_SECRET="+keys[1].Seed()+"\n"; !strings.HasPrefix(got, want) {
		t.Error("existing content was not preserved")
	}
	if load(t, path)[1].Seed() != keys[1].Seed() {
		t.Error("appended USER key not reused")
	}
}

func TestLoadKeysRefusesToOverwriteBadKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), envFile)
	before := "MERCHANT_SECRET=SNOTAVALIDSEED\n"
	if err := os.WriteFile(path, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := loadKeys(path)
	if err == nil {
		t.Fatal("want an error")
	}
	if strings.Contains(err.Error(), "SNOTAVALIDSEED") {
		t.Error("error repeats the secret")
	}
	if read(t, path) != before {
		t.Error("file was changed")
	}
}

func TestSummaryHidesSecrets(t *testing.T) {
	keys := []*keypair.Full{keypair.MustRandom(), keypair.MustRandom()}
	var out strings.Builder
	printSummary(&out, keys, make([]horizon.Account, 2))
	for _, kp := range keys {
		if !strings.Contains(out.String(), kp.Address()) {
			t.Error("public key missing")
		}
		if strings.Contains(out.String(), kp.Seed()) {
			t.Error("secret key printed")
		}
	}
}
