package signer

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/elliottech/lighter-go/signer"
	"github.com/elliottech/lighter-go/types/txtypes"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/jareeee/lighter-perpetual-bot/internal/live"
)

const account = 987654 // a dummy

// throwaway writes a new key to a file and returns the path, its hex digits
// and its public key.
func throwaway(t *testing.T) (path, digits string, public []byte) {
	t.Helper()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	digits = hex.EncodeToString(crypto.FromECDSA(key))
	return keyFile(t, digits+"\n", 0o600), digits, crypto.CompressPubkey(&key.PublicKey)
}

func keyFile(t *testing.T, text string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func load(t *testing.T, path string, chain Chain) *Key {
	t.Helper()
	k, err := Load(path, chain, account, 5)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestOrder(t *testing.T) {
	path, _, public := throwaway(t)
	expires := time.UnixMilli(1767326400123)
	tests := []struct {
		name  string
		order live.Order
		want  txtypes.OrderInfo
	}{
		{"buy", live.Order{Buy: true, Size: 300, Price: 1015},
			txtypes.OrderInfo{MarketIndex: 7, ClientOrderIndex: 42, BaseAmount: 300, Price: 1015, Type: txtypes.MarketOrder}},
		{"reduce-only sell", live.Order{Size: 200, Price: 990, ReduceOnly: true},
			txtypes.OrderInfo{MarketIndex: 7, ClientOrderIndex: 42, BaseAmount: 200, Price: 990, IsAsk: 1, ReduceOnly: 1, Type: txtypes.MarketOrder}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tx, err := load(t, path, Testnet).Order(7, 42, tt.order, 11, expires)
			if err != nil {
				t.Fatal(err)
			}
			var got txtypes.L2CreateOrderTxInfo
			if err := json.Unmarshal([]byte(tx.Info), &got); err != nil {
				t.Fatal(err)
			}
			if tx.Type != txtypes.TxTypeL2CreateOrder || *got.OrderInfo != tt.want || got.AccountIndex != account || got.ApiKeyIndex != 5 ||
				got.Nonce != 11 || got.ExpiredAt != expires.UnixMilli() {
				t.Errorf("order = %+v, info %+v; want %+v", got, *got.OrderInfo, tt.want)
			}
			// What is signed is what Info says, for this chain only.
			hash, err := got.Hash(uint32(Testnet))
			if err != nil || hex.EncodeToString(hash) != tx.Hash {
				t.Errorf("hash = %s, want that of the info, %x, %v", tx.Hash, hash, err)
			}
			if !crypto.VerifySignature(public, sdk.ECDSASigningHash(hash), got.Sig) {
				t.Error("the signature does not verify")
			}
			other, err := load(t, path, Mainnet).Order(7, 42, tt.order, 11, expires)
			if err != nil || other.Hash == tx.Hash {
				t.Errorf("the hash is the same on both chains, or %v", err)
			}
		})
	}
}

func TestCancel(t *testing.T) {
	path, _, public := throwaway(t)
	tx, err := load(t, path, Mainnet).Cancel(7, 42, 12, time.UnixMilli(1767326400000))
	if err != nil {
		t.Fatal(err)
	}
	var got txtypes.L2CancelOrderTxInfo
	if err := json.Unmarshal([]byte(tx.Info), &got); err != nil {
		t.Fatal(err)
	}
	hash, err := got.Hash(uint32(Mainnet))
	if err != nil || tx.Type != txtypes.TxTypeL2CancelOrder || got.MarketIndex != 7 || got.Index != 42 || got.Nonce != 12 || hex.EncodeToString(hash) != tx.Hash {
		t.Errorf("cancel = %+v, hash %x, %v; want market 7, order 42, nonce 12", got, hash, err)
	}
	if !crypto.VerifySignature(public, sdk.ECDSASigningHash(hash), got.Sig) {
		t.Error("the signature does not verify")
	}
}

func TestAuthToken(t *testing.T) {
	path, _, public := throwaway(t)
	token, err := load(t, path, Mainnet).AuthToken(time.Unix(1767326400, 0))
	message, signature, ok := cutLast(token, ":")
	if err != nil || !ok || message != fmt.Sprintf("1767326400:%d:5", account) {
		t.Fatalf("token for %q, %v", message, err)
	}
	sig, err := hex.DecodeString(signature)
	if err != nil || !crypto.VerifySignature(public, sdk.ECDSASigningHash([]byte(message)), sig) {
		t.Errorf("the signature does not verify, %v", err)
	}
}

func cutLast(s, sep string) (before, after string, ok bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}

func TestRefusesToSign(t *testing.T) {
	path, _, _ := throwaway(t)
	k := load(t, path, Testnet)
	good, soon := live.Order{Buy: true, Size: 1, Price: 1}, time.UnixMilli(1767326400000)
	order := func(id int64, change func(*live.Order), nonce int64, expires time.Time) error {
		o := good
		change(&o)
		_, err := k.Order(7, id, o, nonce, expires)
		return err
	}
	same := func(*live.Order) {}
	if err := order(1, same, 0, soon); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"no client order id":        order(0, same, 0, soon),
		"no size":                   order(1, func(o *live.Order) { o.Size = 0; o.ReduceOnly = true }, 0, soon),
		"no price":                  order(1, func(o *live.Order) { o.Price = 0 }, 0, soon),
		"a price that is cut to 32": order(1, func(o *live.Order) { o.Price = 1<<32 + 5 }, 0, soon),
		"a nonce below 0":           order(1, same, -1, soon),
		"no expiry":                 order(1, same, 0, time.Time{}),
		"a cancel of nothing":       func() error { _, err := k.Cancel(7, 0, 0, soon); return err }(),
	} {
		if err == nil {
			t.Errorf("%s: signed", name)
		}
	}
}

func TestLoadRefuses(t *testing.T) {
	_, digits, _ := throwaway(t)
	inRepository := keyFile(t, digits, 0o600)
	if err := os.Mkdir(filepath.Join(filepath.Dir(inRepository), ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(inRepository, link); err != nil {
		t.Fatal(err)
	}
	tests := []struct{ name, path, want string }{
		{"readable by the group", keyFile(t, digits, 0o640), "chmod 600"},
		{"readable by all", keyFile(t, digits, 0o604), "chmod 600"},
		{"in a repository", inRepository, "Git repository"},
		{"a link into a repository", link, "Git repository"},
		{"missing", filepath.Join(t.TempDir(), "none"), "no such file"},
		{"a directory", t.TempDir(), "not a regular file"},
		{"empty", keyFile(t, "", 0o600), "64 hex digits"},
		{"too short", keyFile(t, digits[:62], 0o600), "64 hex digits"},
		{"with a name", keyFile(t, "key="+digits, 0o600), "64 hex digits"},
		{"two keys", keyFile(t, digits+"\n"+digits, 0o600), "64 hex digits"},
		{"a Schnorr key", keyFile(t, digits+digits[:16], 0o600), "create an ECDSA key"},
		{"zero", keyFile(t, strings.Repeat("0", 64), 0o600), "no valid ECDSA key"},
	}
	for _, tt := range tests {
		k, err := Load(tt.path, Testnet, account, 5)
		if k != nil || err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want an error with %q", tt.name, err, tt.want)
		} else if strings.Contains(err.Error(), digits[:8]) {
			t.Errorf("%s: the error shows the key", tt.name)
		}
	}
	if _, err := Load(keyFile(t, digits, 0o600), 1, account, 5); err == nil {
		t.Error("loaded for an unknown chain")
	}
	if _, err := Load(keyFile(t, " 0x"+digits+"\n", 0o400), Testnet, account, 5); err != nil {
		t.Errorf("with 0x and spaces around it: %v", err)
	}
}

// The private key 1 has a known address in the SDK's own tests.
func TestAddress(t *testing.T) {
	k := load(t, keyFile(t, strings.Repeat("0", 63)+"1", 0o600), Mainnet)
	if got := k.Address(); got != "0xc7cddbf948d1f78144306ac73f197482fe035c2a" {
		t.Errorf("Address = %s", got)
	}
}

func TestKeyIsNotPrinted(t *testing.T) {
	path, _, _ := throwaway(t)
	k := load(t, path, Testnet)
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x", "%d", "%q"} {
		if got := fmt.Sprintf(verb, k); got != "signer.Key" {
			t.Errorf("%s prints %q", verb, got)
		}
	}
}
