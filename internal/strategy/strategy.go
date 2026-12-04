package strategy

// Strategy is a parsed strategy file.
type Strategy struct {
	SchemaVersion      int
	Name               string
	Symbol             string
	Interval           string
	CandleStartHourUTC int
	DecisionHoursUTC   []int
	MinHistoryCandles  int
	Features           []Feature
	Model              Model
	Signal             Signal
	Metadata           Metadata
}

// Feature is one model input, for example the close log return at a lag.
type Feature struct {
	Type string
	Lag  int
}

// Model maps features to a prediction.
type Model struct {
	Type    string
	Weights []float64
	Bias    float64
}

// Signal is the signal rule that turns a prediction into a direction.
type Signal struct {
	Type string
}

// Metadata records where the strategy came from. The bot never acts on it.
type Metadata struct {
	TrainedAt         string
	SourceModelFile   string
	SourceModelSHA256 string
}
