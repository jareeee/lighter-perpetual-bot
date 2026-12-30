package lighter

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSend(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/sendTx" || r.URL.RawQuery != "" ||
			r.PostForm.Get("tx_type") != "14" || r.PostForm.Get("tx_info") != `{"a": "b&c=+"}` {
			t.Errorf("unexpected request %s %s with %v", r.Method, r.URL, r.PostForm)
		}
		reply(200, `{"code": 200, "tx_hash": "abc", "predicted_execution_time_ms": 1}`)(w, r)
	})
	if hash, err := c.Send(t.Context(), 14, `{"a": "b&c=+"}`); err != nil || hash != "abc" {
		t.Errorf("Send = %q, %v", hash, err)
	}
	for name, body := range map[string]string{"no hash": `{"code": 200}`, "refused": `{"code": 21104, "message": "invalid nonce"}`} {
		if _, err := serve(t, reply(200, body)).Send(t.Context(), 14, "{}"); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestErrorsHideTheAccount(t *testing.T) {
	c := New("http://127.0.0.1:1/api/v1", nil, 0)
	_, nonce := c.NextNonce(t.Context(), 424242, 5, time.Time{})
	_, account := c.Account(t.Context(), 424242, time.Time{})
	_, send := c.Send(t.Context(), 14, `{"AccountIndex": 424242}`)
	for path, err := range map[string]error{"/nextNonce": nonce, "/account": account, "/sendTx": send} {
		if err == nil || strings.Contains(err.Error(), "424242") || !strings.Contains(err.Error(), "lighter "+path+": ") || !Transient(err) {
			t.Errorf("%s: error = %v; want a transient one with the path and without the account", path, err)
		}
	}
}

func TestNextNonce(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/nextNonce" || r.URL.RawQuery != "account_index=42&api_key_index=5" {
			t.Errorf("unexpected request %s", r.URL)
		}
		at(day, `{"code": 200, "nonce": 0}`)(w, r)
	})
	if n, err := c.NextNonce(t.Context(), 42, 5, day.Add(-time.Minute)); err != nil || n != 0 {
		t.Errorf("NextNonce = %d, %v; want 0", n, err)
	}
	if _, err := c.NextNonce(t.Context(), 42, 5, day); !errors.Is(err, ErrStale) {
		t.Errorf("error = %v, want ErrStale", err)
	}
	for _, body := range []string{`{"code": 200}`, `{"code": 200, "nonce": -1}`} {
		if _, err := serve(t, at(day, body)).NextNonce(t.Context(), 42, 5, time.Time{}); err == nil {
			t.Errorf("%s: no error", body)
		}
	}
}

func TestTx(t *testing.T) {
	with := func(status, event string) string {
		return `{"code": 200, "hash": "abc", "nonce": 9, "event_info": ` + strconv.Quote(event) + `, "status": ` + status + `}`
	}
	found := func(status string) string { return with(status, `{"m": 7, "ae": ""}`) }
	failed := Tx{Status: TxFailed, At: day, Nonce: 9, Reason: "dummy reason"}
	tests := []struct {
		name string
		code int
		body string
		want Tx
		err  string
	}{
		{"failed", 200, with("0", `{"ae": "dummy reason"}`), failed, ""},
		{"refused", 200, with("0", `{"code": 1, "message": "dummy reason"}`), failed, ""},
		{"failed without a reason", 200, with("0", ""), Tx{Status: TxFailed, At: day, Nonce: 9}, ""},
		{"in a block without effect", 200, with("2", `{"ae": "dummy reason"}`), failed, ""},
		{"in a new block without effect", 200, with("3", `{"ae": "dummy reason"}`), failed, ""},
		{"an unreadable event", 200, with("2", `{"ae`), Tx{}, "event"},
		{"pending", 200, found("1"), Tx{Status: TxPending, At: day, Nonce: 9}, ""},
		{"executed", 200, found("2"), Tx{Status: TxExecuted, At: day, Nonce: 9}, ""},
		{"executed, not final", 200, found("3"), Tx{Status: TxExecuted, At: day, Nonce: 9}, ""},
		{"not found", 400, `{"code": 21500, "message": "transaction not found"}`, Tx{Status: TxNotFound, At: day}, ""},
		{"another error", 400, `{"code": 21501, "message": "dummy"}`, Tx{}, "21501"},
		{"unknown status", 200, found("4"), Tx{}, "unknown status 4"},
		{"no status", 200, `{"code": 200, "hash": "abc", "nonce": 9}`, Tx{}, "no status"},
		{"another hash", 200, strings.Replace(found("2"), "abc", "abd", 1), Tx{}, "another one"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := serve(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/tx" || r.URL.RawQuery != "by=hash&value=abc" {
					t.Errorf("unexpected request %s", r.URL)
				}
				w.Header().Set("Date", day.Format(http.TimeFormat))
				reply(tt.code, tt.body)(w, r)
			})
			got, err := c.Tx(t.Context(), "abc", day.Add(-time.Minute))
			if got != tt.want || (err == nil) != (tt.err == "") || err != nil && !strings.Contains(err.Error(), tt.err) {
				t.Errorf("Tx = %+v, %v; want %+v and an error with %q", got, err, tt.want, tt.err)
			}
			if _, err := c.Tx(t.Context(), "abc", day); tt.err == "" && !errors.Is(err, ErrStale) {
				t.Errorf("error = %v, want ErrStale", err)
			}
		})
	}
	if TxNotFound.String() != "not found" || TxExecuted.String() != "executed" {
		t.Errorf("names: %s, %s", TxNotFound, TxExecuted)
	}
}
