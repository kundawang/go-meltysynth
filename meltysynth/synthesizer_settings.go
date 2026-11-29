package meltysynth

import "errors"

const (
	synth_DefaultBlockSize             int32 = 64
	synth_DefaultMaximumPolyphony      int32 = 64
	synth_DefaultEnableReverbAndChorus bool  = true
	synth_DefaultEnableAftertouch      bool  = false

	// The gain boost at pressure 127, in decibels. An amplitude gain of
	// 6 dB means that full pressure doubles the amplitude of the note.
	synth_DefaultAftertouchSensitivity float32 = 6

	// Upper bound for AftertouchSensitivity, and the hard limit for the
	// combined polyphonic + channel aftertouch gain (about 18 dB).
	synth_MaxAftertouchSensitivity float32 = 24
	aftertouch_MaxGain             float32 = 8
)

type SynthesizerSettings struct {
	SampleRate            int32
	BlockSize             int32
	MaximumPolyphony      int32
	EnableReverbAndChorus bool

	// EnableAftertouch opts into the aftertouch (pressure) response of the
	// MIDI messages 0xA0 (polyphonic key pressure) and 0xD0 (channel
	// pressure). It is disabled by default so that existing output stays
	// bit-identical.
	//
	// When enabled, the gain of a voice is multiplied by
	//
	//   10 ^ (sensitivity * keyPressure / 127 / 20)
	//
	// for the pressure of its own key and again by
	//
	//   10 ^ (sensitivity * channelPressure / 127 / 20)
	//
	// for the channel pressure, where "sensitivity" is
	// AftertouchSensitivity in decibels. Pressure 0 leaves the gain
	// unchanged. The combined gain is clamped to a maximum of 8.
	EnableAftertouch bool

	// EnableAftertouchResponse is accepted as an alias for EnableAftertouch.
	EnableAftertouchResponse bool

	// AftertouchSensitivity is the gain increase in decibels at pressure 127.
	// Zero (or a negative / NaN value) selects the default of 6 dB. Values
	// above 24 dB are clamped.
	AftertouchSensitivity float32
}

func NewSynthesizerSettings(sampleRate int32) *SynthesizerSettings {
	result := new(SynthesizerSettings)

	result.SampleRate = sampleRate
	result.BlockSize = synth_DefaultBlockSize
	result.MaximumPolyphony = synth_DefaultMaximumPolyphony
	result.EnableReverbAndChorus = synth_DefaultEnableReverbAndChorus
	result.EnableAftertouch = synth_DefaultEnableAftertouch
	result.AftertouchSensitivity = synth_DefaultAftertouchSensitivity

	return result
}

// IsAftertouchEnabled reports whether the aftertouch response is switched on.
func (settings *SynthesizerSettings) IsAftertouchEnabled() bool {
	if settings == nil {
		return false
	}
	return settings.EnableAftertouch || settings.EnableAftertouchResponse
}

// SetEnableAftertouch turns the aftertouch response on or off.
func (settings *SynthesizerSettings) SetEnableAftertouch(enabled bool) *SynthesizerSettings {
	settings.EnableAftertouch = enabled
	settings.EnableAftertouchResponse = enabled
	return settings
}

// normalizeAftertouchSensitivity maps zero, negative and NaN values to the
// default and clamps excessive values, so that the resulting gain is always
// finite and bounded.
func normalizeAftertouchSensitivity(value float32) float32 {
	if !(value > 0) {
		return synth_DefaultAftertouchSensitivity
	}
	if value > synth_MaxAftertouchSensitivity {
		return synth_MaxAftertouchSensitivity
	}
	return value
}

func (settings *SynthesizerSettings) validate() error {
	if !(16000 <= settings.SampleRate && settings.SampleRate <= 192000) {
		return errors.New("the sample rate must be between 16000 and 192000")
	}

	if !(8 <= settings.BlockSize && settings.BlockSize <= 1024) {
		return errors.New("the block size must be between 8 and 1024")
	}

	if !(8 <= settings.MaximumPolyphony && settings.MaximumPolyphony <= 256) {
		return errors.New("the maximum number of polyphony must be between 8 and 256")
	}

	return nil
}
