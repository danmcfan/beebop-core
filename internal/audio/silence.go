package audio

import (
	"errors"
	"math"
	"time"
)

const (
	defaultInitialNoiseFloorDBFS = -55.0
	defaultNoiseFloorMarginDB    = 10.0
)

// SilenceEndpointConfig controls runtime endpointing behavior.
type SilenceEndpointConfig struct {
	FrameDuration         time.Duration
	MinDuration           time.Duration
	SilenceDuration       time.Duration
	NoiseFloorMarginDB    float64
	InitialNoiseFloorDBFS float64
	// SpeechStartFrames is how many consecutive loud frames start speech.
	// Values <= 1 start speech on the first loud frame. Use more frames to
	// ignore short clicks and bumps.
	SpeechStartFrames int
}

// SilenceEndpointer tracks rolling energy and detects end-of-utterance silence.
type SilenceEndpointer struct {
	cfg SilenceEndpointConfig

	totalDuration   time.Duration
	silenceDuration time.Duration
	noiseFloorDBFS  float64
	speechStarted   bool
	loudFrames      int
}

// NewSilenceEndpointer validates config and returns a detector instance.
func NewSilenceEndpointer(cfg SilenceEndpointConfig) (*SilenceEndpointer, error) {
	if cfg.FrameDuration <= 0 {
		return nil, errors.New("frame duration must be > 0")
	}
	if cfg.MinDuration <= 0 {
		return nil, errors.New("min duration must be > 0")
	}
	if cfg.SilenceDuration <= 0 {
		return nil, errors.New("silence duration must be > 0")
	}
	if cfg.NoiseFloorMarginDB <= 0 {
		cfg.NoiseFloorMarginDB = defaultNoiseFloorMarginDB
	}
	if cfg.InitialNoiseFloorDBFS == 0 {
		cfg.InitialNoiseFloorDBFS = defaultInitialNoiseFloorDBFS
	}
	return &SilenceEndpointer{
		cfg:            cfg,
		noiseFloorDBFS: cfg.InitialNoiseFloorDBFS,
	}, nil
}

// ObserveFrame updates the detector with one frame and reports stop condition.
func (e *SilenceEndpointer) ObserveFrame(frame []int16) bool {
	if e == nil {
		return false
	}
	dbfs := RMSDBFS(frame)
	return e.ObserveFrameDBFS(dbfs)
}

// ObserveFrameDBFS updates the detector with one frame level in dBFS.
func (e *SilenceEndpointer) ObserveFrameDBFS(dbfs float64) bool {
	if e == nil {
		return false
	}
	e.totalDuration += e.cfg.FrameDuration
	threshold := e.noiseFloorDBFS + e.cfg.NoiseFloorMarginDB

	if !e.speechStarted {
		// Track ambient floor while waiting for speech onset.
		if dbfs < e.noiseFloorDBFS {
			e.noiseFloorDBFS = dbfs
		} else {
			e.noiseFloorDBFS = 0.98*e.noiseFloorDBFS + 0.02*dbfs
		}
		if dbfs > threshold {
			e.loudFrames++
			if e.loudFrames >= max(1, e.cfg.SpeechStartFrames) {
				e.speechStarted = true
				e.silenceDuration = 0
			}
		} else {
			e.loudFrames = 0
		}
		return false
	}

	if dbfs <= threshold {
		e.silenceDuration += e.cfg.FrameDuration
		e.noiseFloorDBFS = 0.95*e.noiseFloorDBFS + 0.05*dbfs
	} else {
		e.silenceDuration = 0
	}

	return e.totalDuration >= e.cfg.MinDuration && e.silenceDuration >= e.cfg.SilenceDuration
}

// NoiseFloorDBFS reports the current ambient noise floor estimate.
func (e *SilenceEndpointer) NoiseFloorDBFS() float64 {
	if e == nil {
		return 0
	}
	return e.noiseFloorDBFS
}

// SpeechStarted reports whether a speech onset has been observed.
func (e *SilenceEndpointer) SpeechStarted() bool {
	if e == nil {
		return false
	}
	return e.speechStarted
}

// RMSDBFS converts PCM16 samples to RMS dBFS in the range [-96, 0].
func RMSDBFS(samples []int16) float64 {
	metrics := AnalyzePCM16(samples)
	if metrics.RMSNormalized <= 0 {
		return -96.0
	}
	dbfs := 20.0 * math.Log10(metrics.RMSNormalized)
	if dbfs < -96.0 {
		return -96.0
	}
	if dbfs > 0 {
		return 0
	}
	return dbfs
}
