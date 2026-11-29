package meltysynth

import (
	"math"
	"testing"
)

// Sostenuto pedal (CC66) tests.
//
// The tests build a minimal in-memory SoundFont whose single sample is a
// constant value, so that a sounding voice is easy to detect both by the
// internal voice state and by the RMS level of the rendered output.

const sostenutoTestSampleRate int32 = 44100

func newSostenutoTestSynthesizer(t *testing.T) *Synthesizer {
	t.Helper()

	const sampleLength = 1000
	waveData := make([]int16, sampleLength+1)
	for i := range waveData {
		waveData[i] = 16384
	}

	sample := &SampleHeader{
		Name:          "test",
		Start:         0,
		End:           sampleLength,
		StartLoop:     0,
		EndLoop:       sampleLength,
		SampleRate:    sostenutoTestSampleRate,
		OriginalPitch: 60,
	}

	gs := newSostenutoTestGenerators()
	gs[gen_SampleID] = 0
	gs[gen_SampleModes] = int16(loop_Continuous)

	instrumentRegion := &InstrumentRegion{
		Sample: sample,
		gs:     gs,
	}
	instrument := &Instrument{
		Name:    "test",
		Regions: []*InstrumentRegion{instrumentRegion},
	}

	var presetGs [61]int16
	presetGs[gen_Instrument] = 0
	presetGs[gen_KeyRange] = 0x7F00
	presetGs[gen_VelocityRange] = 0x7F00
	presetRegion := &PresetRegion{
		Instrument: instrument,
		gs:         presetGs,
	}
	preset := &Preset{
		Name:        "test",
		PatchNumber: 0,
		BankNumber:  0,
		Regions:     []*PresetRegion{presetRegion},
	}

	soundFont := &SoundFont{
		BitsPerSample: 16,
		WaveData:      waveData,
		SampleHeaders: []*SampleHeader{sample},
		Presets:       []*Preset{preset},
		Instruments:   []*Instrument{instrument},
	}

	settings := NewSynthesizerSettings(sostenutoTestSampleRate)
	settings.EnableReverbAndChorus = false
	synthesizer, err := NewSynthesizer(soundFont, settings)
	if err != nil {
		t.Fatalf("failed to create the test synthesizer: %v", err)
	}

	return synthesizer
}

// newSostenutoTestGenerators mirrors the default generators assigned by
// createInstrumentRegion, so that the synthetic SoundFont behaves like one
// loaded from a file.
func newSostenutoTestGenerators() [61]int16 {
	var gs [61]int16

	gs[gen_InitialFilterCutoffFrequency] = 13500
	gs[gen_DelayModulationLfo] = -12000
	gs[gen_DelayVibratoLfo] = -12000
	gs[gen_DelayModulationEnvelope] = -12000
	gs[gen_AttackModulationEnvelope] = -12000
	gs[gen_HoldModulationEnvelope] = -12000
	gs[gen_DecayModulationEnvelope] = -12000
	gs[gen_ReleaseModulationEnvelope] = -12000
	gs[gen_DelayVolumeEnvelope] = -12000
	gs[gen_AttackVolumeEnvelope] = -12000
	gs[gen_HoldVolumeEnvelope] = -12000
	gs[gen_DecayVolumeEnvelope] = -12000
	gs[gen_ReleaseVolumeEnvelope] = -12000
	gs[gen_KeyRange] = 0x7F00
	gs[gen_VelocityRange] = 0x7F00
	gs[gen_KeyNumber] = -1
	gs[gen_Velocity] = -1
	gs[gen_ScaleTuning] = 100
	gs[gen_OverridingRootKey] = -1

	return gs
}

func renderSostenutoTestLength(s *Synthesizer, seconds float64) float64 {
	frames := int(seconds * float64(s.SampleRate))
	left := make([]float32, frames)
	right := make([]float32, frames)
	s.Render(left, right)

	var sum float64
	for i := range left {
		sum += float64(left[i]) * float64(left[i])
	}
	return math.Sqrt(sum / float64(frames))
}

// soundingVoiceCount counts the active voices of the given note that are
// still producing sound. A voice that is held by a pedal has not entered the
// release stage yet, while a released voice fades out and becomes inaudible.
func soundingVoiceCount(s *Synthesizer, channel int32, key int32) int {
	count := 0
	for i := int32(0); i < s.voices.activeVoiceCount; i++ {
		v := s.voices.voices[i]
		if v.channel != channel || v.key != key {
			continue
		}
		if v.noteGain < nonAudible || v.volEnv.value <= nonAudible {
			continue
		}
		count++
	}
	return count
}

func requireSounding(t *testing.T, s *Synthesizer, channel int32, key int32, want int) {
	t.Helper()
	if got := soundingVoiceCount(s, channel, key); got != want {
		t.Fatalf("channel %d key %d: expected %d sounding voices, got %d", channel, key, want, got)
	}
}

func pressSostenuto(s *Synthesizer, channel int32) {
	s.ProcessMidiMessage(channel, 0xB0, 0x42, 127)
}

func releaseSostenuto(s *Synthesizer, channel int32) {
	s.ProcessMidiMessage(channel, 0xB0, 0x42, 0)
}

func pressHoldPedal(s *Synthesizer, channel int32) {
	s.ProcessMidiMessage(channel, 0xB0, 0x40, 127)
}

func releaseHoldPedal(s *Synthesizer, channel int32) {
	s.ProcessMidiMessage(channel, 0xB0, 0x40, 0)
}

// TestSostenutoFixedEventSequence is the fixed event sequence of the task:
// press C, press CC66, press E, then release both keys in order. Only C must
// be held by the pedal.
func TestSostenutoFixedEventSequence(t *testing.T) {
	s := newSostenutoTestSynthesizer(t)

	// Press C and let it sound.
	s.NoteOn(0, 60, 100)
	renderSostenutoTestLength(s, 0.05)
	requireSounding(t, s, 0, 60, 1)

	// The pedal locks C, but not the E that is pressed afterwards.
	pressSostenuto(s, 0)
	s.NoteOn(0, 64, 100)
	renderSostenutoTestLength(s, 0.05)
	requireSounding(t, s, 0, 64, 1)

	// Release C first: it must keep sounding because of the pedal.
	s.NoteOff(0, 60)
	renderSostenutoTestLength(s, 0.05)
	requireSounding(t, s, 0, 60, 1)
	if rms := renderSostenutoTestLength(s, 0.05); rms < 1.0e-3 {
		t.Fatalf("expected output while C is held by the pedal, got RMS %v", rms)
	}

	// Release E: it was pressed after the pedal, so it must stop at once.
	s.NoteOff(0, 64)
	renderSostenutoTestLength(s, 0.05)
	requireSounding(t, s, 0, 64, 0)
	requireSounding(t, s, 0, 60, 1)

	// Releasing the pedal releases C. Its release time is short (10 ms), so
	// any output after that must have decayed to silence.
	releaseSostenuto(s, 0)
	renderSostenutoTestLength(s, 0.05)
	requireSounding(t, s, 0, 60, 0)
	if rms := renderSostenutoTestLength(s, 0.05); rms > 1.0e-4 {
		t.Fatalf("expected silence after the pedal was released, got RMS %v", rms)
	}
}

func TestSostenutoDoesNotHoldNotesPressedWhileDown(t *testing.T) {
	s := newSostenutoTestSynthesizer(t)

	pressSostenuto(s, 0)
	s.NoteOn(0, 60, 100)
	renderSostenutoTestLength(s, 0.05)

	s.NoteOff(0, 60)
	renderSostenutoTestLength(s, 0.05)
	requireSounding(t, s, 0, 60, 0)

	// The pedal is still down, but a note pressed after it is not locked.
	releaseSostenuto(s, 0)
	renderSostenutoTestLength(s, 0.05)
	requireSounding(t, s, 0, 60, 0)
}

func TestSostenutoSameKeyRetrigger(t *testing.T) {
	s := newSostenutoTestSynthesizer(t)

	// The first C is locked by the pedal.
	s.NoteOn(0, 60, 100)
	renderSostenutoTestLength(s, 0.05)
	pressSostenuto(s, 0)

	// Release and re-press the same key while the pedal is down. The new
	// note is a separate voice and must not be locked.
	s.NoteOff(0, 60)
	renderSostenutoTestLength(s, 0.02)
	s.NoteOn(0, 60, 100)
	renderSostenutoTestLength(s, 0.05)
	requireSounding(t, s, 0, 60, 2)

	// The note-off releases the new note only; the old one stays held.
	s.NoteOff(0, 60)
	renderSostenutoTestLength(s, 0.05)
	requireSounding(t, s, 0, 60, 1)

	releaseSostenuto(s, 0)
	renderSostenutoTestLength(s, 0.1)
	requireSounding(t, s, 0, 60, 0)
}

func TestSostenutoIsPerChannel(t *testing.T) {
	s := newSostenutoTestSynthesizer(t)

	s.NoteOn(0, 60, 100)
	s.NoteOn(1, 64, 100)
	renderSostenutoTestLength(s, 0.05)

	// The pedal on channel 0 must not lock channel 1.
	pressSostenuto(s, 0)

	s.NoteOff(0, 60)
	s.NoteOff(1, 64)
	renderSostenutoTestLength(s, 0.05)

	requireSounding(t, s, 0, 60, 1)
	requireSounding(t, s, 1, 64, 0)

	releaseSostenuto(s, 0)
	renderSostenutoTestLength(s, 0.1)
	requireSounding(t, s, 0, 60, 0)
}

func TestSostenutoWithHoldPedal(t *testing.T) {
	s := newSostenutoTestSynthesizer(t)

	s.NoteOn(0, 60, 100)
	renderSostenutoTestLength(s, 0.05)

	// Both pedals go down at the same time.
	pressSostenuto(s, 0)
	pressHoldPedal(s, 0)

	s.NoteOff(0, 60)
	renderSostenutoTestLength(s, 0.05)
	requireSounding(t, s, 0, 60, 1)

	// With the hold pedal still down, C must stay audible after CC66 is up.
	releaseSostenuto(s, 0)
	renderSostenutoTestLength(s, 0.05)
	requireSounding(t, s, 0, 60, 1)

	// Only releasing the hold pedal finally releases C.
	releaseHoldPedal(s, 0)
	renderSostenutoTestLength(s, 0.1)
	requireSounding(t, s, 0, 60, 0)
}

func TestSostenutoAllNotesOff(t *testing.T) {
	for _, tc := range []struct {
		name      string
		parameter int32
		immediate bool
	}{
		{"all notes off", 0x7B, false},
		{"all sound off", 0x78, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSostenutoTestSynthesizer(t)

			s.NoteOn(0, 60, 100)
			renderSostenutoTestLength(s, 0.05)
			pressSostenuto(s, 0)
			s.NoteOff(0, 60)
			renderSostenutoTestLength(s, 0.05)
			requireSounding(t, s, 0, 60, 1)

			s.ProcessMidiMessage(0, 0xB0, tc.parameter, 0)
			renderSostenutoTestLength(s, 0.1)
			requireSounding(t, s, 0, 60, 0)
		})
	}
}

func TestSostenutoResetAllControllers(t *testing.T) {
	s := newSostenutoTestSynthesizer(t)

	s.NoteOn(0, 60, 100)
	renderSostenutoTestLength(s, 0.05)
	pressSostenuto(s, 0)
	s.NoteOff(0, 60)
	renderSostenutoTestLength(s, 0.05)
	requireSounding(t, s, 0, 60, 1)

	// Resetting the controllers behaves like lifting the pedal.
	s.ProcessMidiMessage(0, 0xB0, 0x79, 0)
	renderSostenutoTestLength(s, 0.1)
	requireSounding(t, s, 0, 60, 0)
}

// TestSostenutoGlobalAllNotesOff covers the global All Notes Off used by the
// sequencer when it loops, with the pedal still down.
func TestSostenutoGlobalAllNotesOff(t *testing.T) {
	s := newSostenutoTestSynthesizer(t)

	s.NoteOn(0, 60, 100)
	renderSostenutoTestLength(s, 0.05)
	pressSostenuto(s, 0)
	s.NoteOff(0, 60)
	renderSostenutoTestLength(s, 0.05)
	requireSounding(t, s, 0, 60, 1)

	s.NoteOffAll(false)
	renderSostenutoTestLength(s, 0.1)
	requireSounding(t, s, 0, 60, 0)

	// The pedal state itself stays down, but new notes are still playable.
	s.NoteOn(0, 64, 100)
	renderSostenutoTestLength(s, 0.05)
	requireSounding(t, s, 0, 64, 1)
}

// TestHoldPedalBehaviorUnchanged makes sure the existing CC64 behavior is
// untouched: a note pressed while the hold pedal is down is also retained.
func TestHoldPedalBehaviorUnchanged(t *testing.T) {
	s := newSostenutoTestSynthesizer(t)

	pressHoldPedal(s, 0)

	s.NoteOn(0, 60, 100)
	renderSostenutoTestLength(s, 0.05)
	s.NoteOff(0, 60)
	renderSostenutoTestLength(s, 0.05)
	requireSounding(t, s, 0, 60, 1)

	releaseHoldPedal(s, 0)
	renderSostenutoTestLength(s, 0.1)
	requireSounding(t, s, 0, 60, 0)
}
