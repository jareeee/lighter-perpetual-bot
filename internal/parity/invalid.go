package parity

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jareeee/lighter-perpetual-bot/internal/strategy"
	"github.com/jareeee/lighter-perpetual-bot/internal/strictjson"
)

// InvalidCase is a strategy document that must be rejected. Document is the
// raw file text, so it can hold text that is not valid JSON.
type InvalidCase struct {
	Name          string
	Document      string
	ExpectedError string
}

// InvalidFixture is an invalid strategy fixture. StrategySHA256 names the
// valid strategy file the cases mutate; checking it is the caller's job.
type InvalidFixture struct {
	StrategySHA256 string
	Cases          []InvalidCase
}

// ParseInvalidFixture decodes an invalid strategy fixture strictly. Every
// case must expect invalid_strategy. Errors name a field path, never a
// value: the documents are close to the real, secret strategy.
func ParseInvalidFixture(data []byte) (InvalidFixture, error) {
	root, err := strictjson.Parse(data)
	if err != nil {
		return InvalidFixture{}, fmt.Errorf("invalid strategy fixture: %w", err)
	}
	d := &strictjson.Decoder{}
	f := d.Object(root, "", "schema_version", "strategy_sha256", "cases")
	fx := InvalidFixture{StrategySHA256: header(d, f)}
	seen := names{}
	for i, n := range d.Array(f["cases"], "cases") {
		p := strictjson.Index("cases", i)
		c := d.Object(n, p, "name", "document", "expected_error")
		k := InvalidCase{
			Name:          seen.add(d, c["name"], p),
			Document:      d.Str(c["document"], strictjson.Join(p, "document")),
			ExpectedError: d.Str(c["expected_error"], strictjson.Join(p, "expected_error")),
		}
		// The JSON decoder turns an unpaired surrogate escape such as \udc80
		// into U+FFFD without an error, so a document holding U+FFFD may not
		// be the text the generator wrote. Strategy files are ASCII, so
		// reject it rather than test the bot against a different document.
		if d.Err() == nil && strings.ContainsRune(k.Document, utf8.RuneError) {
			d.Fail(strictjson.Join(p, "document"), "must not contain U+FFFD (it may be a replaced invalid escape)")
		}
		if d.Err() == nil && k.ExpectedError != strategy.CodeInvalidStrategy {
			d.Fail(strictjson.Join(p, "expected_error"), "must be "+strategy.CodeInvalidStrategy)
		}
		fx.Cases = append(fx.Cases, k)
	}
	if len(fx.Cases) == 0 {
		d.Fail("", "must have at least one case") // so verify cannot pass on an empty file
	}
	if err := d.Err(); err != nil {
		return InvalidFixture{}, fmt.Errorf("invalid strategy fixture: %w", err)
	}
	return fx, nil
}
