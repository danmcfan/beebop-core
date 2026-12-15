package audio

import "math"

type Metrics struct {
	PeakNormalized float64
	RMSNormalized  float64
}

func AnalyzePCM16(samples []int16) Metrics {
	if len(samples) == 0 {
		return Metrics{}
	}

	var peak float64
	var sumSquares float64
	for _, sample := range samples {
		normalized := float64(sample) / 32768.0
		abs := math.Abs(normalized)
		if abs > peak {
			peak = abs
		}
		sumSquares += normalized * normalized
	}

	return Metrics{
		PeakNormalized: peak,
		RMSNormalized:  math.Sqrt(sumSquares / float64(len(samples))),
	}
}
