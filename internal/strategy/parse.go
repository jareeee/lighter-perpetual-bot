package strategy

import "github.com/jareeee/lighter-perpetual-bot/internal/strictjson"

// Parse decodes a strategy file strictly. Every object must have exactly the
// contract's fields, integer fields must be JSON integer literals, and
// floats must be finite. The value rules (see validate) are applied after
// decoding. Any violation is an *InvalidError.
func Parse(data []byte) (Strategy, error) {
	root, err := strictjson.Parse(data)
	if err != nil {
		return Strategy{}, asInvalid(err)
	}
	d := &strictjson.Decoder{}
	f := d.Object(root, "", "schema_version", "name", "symbol", "interval",
		"candle_start_hour_utc", "decision_hours_utc", "min_history_candles",
		"features", "model", "signal", "metadata")
	s := Strategy{
		SchemaVersion:      d.Integer(f["schema_version"], "schema_version"),
		Name:               d.Str(f["name"], "name"),
		Symbol:             d.Str(f["symbol"], "symbol"),
		Interval:           d.Str(f["interval"], "interval"),
		CandleStartHourUTC: d.Integer(f["candle_start_hour_utc"], "candle_start_hour_utc"),
		MinHistoryCandles:  d.Integer(f["min_history_candles"], "min_history_candles"),
	}
	for i, h := range d.Array(f["decision_hours_utc"], "decision_hours_utc") {
		s.DecisionHoursUTC = append(s.DecisionHoursUTC, d.Integer(h, strictjson.Index("decision_hours_utc", i)))
	}
	for i, fn := range d.Array(f["features"], "features") {
		p := strictjson.Index("features", i)
		ff := d.Object(fn, p, "type", "lag")
		s.Features = append(s.Features, Feature{
			Type: d.Str(ff["type"], strictjson.Join(p, "type")),
			Lag:  d.Integer(ff["lag"], strictjson.Join(p, "lag")),
		})
	}
	m := d.Object(f["model"], "model", "type", "weights", "bias")
	s.Model.Type = d.Str(m["type"], "model.type")
	for i, w := range d.Array(m["weights"], "model.weights") {
		s.Model.Weights = append(s.Model.Weights, d.Number(w, strictjson.Index("model.weights", i)))
	}
	s.Model.Bias = d.Number(m["bias"], "model.bias")
	sig := d.Object(f["signal"], "signal", "type")
	s.Signal.Type = d.Str(sig["type"], "signal.type")
	md := d.Object(f["metadata"], "metadata", "trained_at", "source_model_file", "source_model_sha256")
	s.Metadata = Metadata{
		TrainedAt:         d.Str(md["trained_at"], "metadata.trained_at"),
		SourceModelFile:   d.Str(md["source_model_file"], "metadata.source_model_file"),
		SourceModelSHA256: d.Str(md["source_model_sha256"], "metadata.source_model_sha256"),
	}
	if err := d.Err(); err != nil {
		return Strategy{}, asInvalid(err)
	}
	if err := validate(&s); err != nil {
		return Strategy{}, err
	}
	return s, nil
}
