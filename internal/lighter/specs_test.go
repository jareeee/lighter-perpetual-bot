package lighter

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

const specsBody = `{"code": 200, "order_book_details": [
  {"symbol": "ETH", "market_id": 7, "status": "active", "min_initial_margin_fraction": 400,
   "maintenance_margin_fraction": 250, "liquidation_fee": "0.5000", "supported_size_decimals": 3, "supported_price_decimals": 1,
   "min_base_amount": "0.0100", "min_quote_amount": "20.000000"}
]}`

func TestSpecs(t *testing.T) {
	c := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/orderBookDetails" || r.URL.RawQuery != "market_id=7" {
			t.Errorf("unexpected request %s", r.URL)
		}
		_, _ = w.Write([]byte(specsBody))
	})
	got, err := c.Specs(context.Background(), 7)
	want := Specs{MinInitialMargin: 0.04, MaintenanceMargin: 0.025, LiquidationFee: 0.005, SizeDecimals: 3, PriceDecimals: 1, MinBase: 0.01, MinQuote: 20}
	if err != nil || got != want {
		t.Errorf("Specs = %+v, %v; want %+v", got, err, want)
	}
}

func TestSpecsRejects(t *testing.T) {
	tests := []struct{ name, old, new, want string }{
		{"other market", `"market_id": 7`, `"market_id": 8`, "not for perp market 7"},
		{"no market id", `"market_id": 7, `, ``, "not for perp market 7"},
		{"no market", specsBody, `{"code": 200, "order_book_details": []}`, "not for perp market 7"},
		{"inactive", `"active"`, `"inactive"`, "not active"},
		{"no initial margin", `"min_initial_margin_fraction": 400,`, ``, "missing"},
		{"no maintenance margin", `"maintenance_margin_fraction": 250, `, ``, "missing"},
		{"no size decimals", `"supported_size_decimals": 3,`, ``, "missing"},
		{"no price decimals", `"supported_price_decimals": 1,`, ``, "missing"},
		{"negative price decimals", `"supported_price_decimals": 1`, `"supported_price_decimals": -1`, "price decimals"},
		{"zero maintenance margin", `250`, `0`, "maintenance margin"},
		{"maintenance not below initial", `250`, `400`, "maintenance margin"},
		{"initial above the notional", `400`, `10001`, "initial margin"},
		{"negative size decimals", `"supported_size_decimals": 3`, `"supported_size_decimals": -1`, "size decimals"},
		{"too many size decimals", `"supported_size_decimals": 3`, `"supported_size_decimals": 19`, "size decimals"},
		{"no liquidation fee", `"liquidation_fee": "0.5000", `, ``, "liquidation fee"},
		{"negative liquidation fee", `"0.5000"`, `"-1"`, "not a percentage"},
		{"liquidation fee over 100%", `"0.5000"`, `"101"`, "not a percentage"},
		{"minimum base not a number", `"0.0100"`, `"NaN"`, "minimum base"},
		{"negative minimum base", `"0.0100"`, `"-1"`, "must not be negative"},
		{"minimum quote not a number", `"20.000000"`, `""`, "minimum quote"},
		{"negative minimum quote", `"20.000000"`, `"-1"`, "must not be negative"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !strings.Contains(specsBody, tt.old) {
				t.Fatalf("%q is not in the response", tt.old)
			}
			body := strings.Replace(specsBody, tt.old, tt.new, 1)
			_, err := serve(t, reply(200, body)).Specs(context.Background(), 7)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}
